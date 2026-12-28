package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/fsutil"
	"foxsync/internal/snapshot"
)

// Transfers (DESIGN section 79): chunks travel in bundles, several bundles at once. How many adapts itself: a fast line
// needs many to be filled, a slow one or a small server gets slower or fails with too many.

const (
	// bundleBytes is the plaintext one upload bundle is filled with.
	bundleBytes = 4 << 20
	// wideFrom is the number of bundles from which connections of their own are worth their set-up.
	wideFrom = 4
)

// Transfers is how many bundles run at once: at the start and at most (localTransfers against a server on this
// computer: more made the development server fail).
var Transfers, MaxTransfers, localTransfers = 8, 32, 4

// pace runs jobs, several at once, and finds out how many: more as long as that moves more bytes, half as many after a
// failure that says "too much".
type pace struct {
	mu         sync.Mutex
	wake       *sync.Cond
	limit, top int
	running    int
	peak       int // most that ran at once
	now        func() time.Time

	since time.Time // start of the measured round
	bytes int64
	done  int
	best  float64 // bytes per second of the round before
	calm  bool    // stop growing: the last step up brought nothing
}

func newPace(start, top int) *pace {
	p := &pace{limit: max(1, min(start, top)), top: max(1, top), now: time.Now}
	p.wake = sync.NewCond(&p.mu)
	return p
}

// moved notes a finished job of n bytes and adjusts the limit after every round of as many jobs as run at once.
func (p *pace) moved(n int64) {
	p.bytes += n
	if p.done++; p.done < p.limit {
		return
	}
	now := p.now()
	rate := float64(p.bytes) / max(now.Sub(p.since).Seconds(), 0.001)
	switch {
	case p.calm:
	case rate > p.best*1.15:
		p.limit = min(p.top, p.limit*2)
	default:
		p.limit, p.calm = max(1, p.limit*3/4), true
	}
	p.best, p.bytes, p.done, p.since = rate, 0, 0, now
}

// strained halves the limit.
func (p *pace) strained() {
	p.limit, p.calm = max(1, p.limit/2), true
	p.best, p.bytes, p.done, p.since = 0, 0, 0, p.now()
}

// run does n jobs. The first real error stops the rest and is returned (a stopped sibling's is not the cause).
func (p *pace) run(ctx context.Context, n int, job func(ctx context.Context, i int) (int64, error)) error {
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { p.mu.Lock(); p.wake.Broadcast(); p.mu.Unlock() })
	defer stop()
	var first error
	var wg sync.WaitGroup
	p.mu.Lock()
	p.since = p.now()
	for i := range n {
		for p.running >= p.limit && ctx.Err() == nil {
			p.wake.Wait()
		}
		if ctx.Err() != nil {
			break
		}
		p.running++
		p.peak = max(p.peak, p.running)
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := job(ctx, i)
			p.mu.Lock()
			defer p.mu.Unlock()
			p.running--
			if err == nil {
				p.moved(b)
			} else {
				if first == nil || errors.Is(first, context.Canceled) && !errors.Is(err, context.Canceled) {
					first = err
				}
				cancel()
			}
			p.wake.Broadcast()
		}()
	}
	p.mu.Unlock()
	wg.Wait()
	if first == nil {
		return parent.Err() // stopped from outside before everything was done
	}
	return first
}

// peaked is how many jobs ran at once at most.
func (p *pace) peaked() int { p.mu.Lock(); defer p.mu.Unlock(); return p.peak }

func (p *pace) strain() { p.mu.Lock(); p.strained(); p.mu.Unlock() }

func (e *Engine) newPace() *pace {
	if e.API.Local() {
		return newPace(localTransfers, localTransfers)
	}
	return newPace(Transfers, MaxTransfers)
}

// wide is the client for n bundles.
func (e *Engine) wide(n int) (*http.Client, func()) {
	if n < wideFrom {
		return e.API.HTTP, func() {}
	}
	return e.API.Wide(min(n, MaxTransfers))
}

// tooMuch: the server or the line did not manage; fewer at once may.
func tooMuch(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, api.ErrNoBundles) {
		return false
	}
	var ae *api.APIError
	return !errors.As(err, &ae) || transientErr(ctx, err)
}

// fetchBlobs downloads (verifies and caches) the given chunks. The first real error wins.
func (e *Engine) fetchBlobs(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := fsutil.MkdirPrivate(e.St.BlobCacheDir()); err != nil {
		return err
	}
	size := min(api.MaxBundle, max(8, len(ids)/16)) // few: small bundles, so that they still run side by side
	n := (len(ids) + size - 1) / size
	h, done := e.wide(n)
	defer done()
	p := e.newPace()
	if m := api.MeterOf(ctx); m != nil {
		began := time.Now()
		defer func() {
			m.Transfer.Add(int64(time.Since(began)))
			m.Parallel.Store(max(m.Parallel.Load(), int64(p.peaked())))
		}()
	}
	return p.run(ctx, n, func(ctx context.Context, i int) (int64, error) {
		part := ids[i*size : min((i+1)*size, len(ids))]
		var bytes int64
		have := map[string]bool{}
		if len(part) > 1 && e.API.Bundles() {
			err := e.API.GetBundle(ctx, h, part, func(id string, ct []byte) error {
				if _, err := e.openLimited(id, ct); err != nil {
					return nil // asked for again below, on its own: that says what is wrong with it
				}
				have[id] = true
				bytes += int64(len(ct))
				if err := fsutil.WriteFileCache(e.cachePath(id), ct, 0o600); err != nil {
					return err
				}
				opened.Store(e.cachePath(id), true)
				return nil
			})
			if err != nil && tooMuch(ctx, err) {
				p.strain()
			}
		}
		for _, id := range part { // what the bundle did not bring, one by one, with retries and the exact error
			if have[id] {
				continue
			}
			if ctx.Err() != nil {
				return bytes, ctx.Err()
			}
			b, err := e.blobWith(ctx, id, e.openLimited)
			if err != nil {
				return bytes, err
			}
			bytes += int64(len(b))
		}
		return bytes, nil
	})
}

// openLimited is OpenBlob for downloads, many of which arrive at the same time.
func (e *Engine) openLimited(id string, ct []byte) ([]byte, error) {
	defer snapshot.Opening()()
	return e.Keys.OpenBlob(id, ct)
}

// uploadRefs seals and uploads every chunk in refs the server reports missing. The manifest is
// built beforehand, so the order in which chunks go up does not matter. A chunk the file index
// vouched for but that cannot be produced any more yields errStaleIndex.
func (e *Engine) uploadRefs(ctx context.Context, refs []snapshot.ChunkRef, missing map[string]bool) error {
	var bundles [][]snapshot.ChunkRef
	room := 0
	for _, r := range refs {
		if !missing[r.ID] {
			continue
		}
		if len(bundles) == 0 || room < r.Len || len(bundles[len(bundles)-1]) == api.MaxBundle {
			bundles, room = append(bundles, nil), bundleBytes
		}
		bundles[len(bundles)-1] = append(bundles[len(bundles)-1], r)
		room -= r.Len
	}
	return e.uploadBundles(ctx, len(bundles), func(i int) ([]api.Blob, error) {
		var out []api.Blob
		for _, r := range bundles[i] {
			ct, err := e.sealRef(r)
			if err != nil {
				return nil, err
			}
			out = append(out, api.Blob{ID: r.ID, Data: ct})
		}
		return out, nil
	})
}

func (e *Engine) sealRef(r snapshot.ChunkRef) ([]byte, error) {
	pt, err := r.Read()
	if err == nil && e.Keys.BlobID(pt) != r.ID {
		err = errors.New("staged file changed while uploading")
	}
	if err != nil {
		if r.Reused {
			return nil, errStaleIndex
		}
		return nil, err
	}
	return e.Keys.SealBlob(pt)
}

// uploadBundles uploads n bundles; seal produces one when its turn comes.
func (e *Engine) uploadBundles(ctx context.Context, n int, seal func(i int) ([]api.Blob, error)) error {
	if n == 0 {
		return nil
	}
	h, done := e.wide(n)
	defer done()
	p := e.newPace()
	if m := api.MeterOf(ctx); m != nil {
		began := time.Now()
		defer func() {
			m.Transfer.Add(int64(time.Since(began)))
			m.Parallel.Store(max(m.Parallel.Load(), int64(p.peaked())))
		}()
	}
	return p.run(ctx, n, func(ctx context.Context, i int) (int64, error) {
		began := time.Now()
		blobs, err := seal(i)
		if m := api.MeterOf(ctx); m != nil {
			m.Encrypt.Add(int64(time.Since(began)))
		}
		if err != nil {
			return 0, err
		}
		var bytes int64
		alone := map[string]bool{} // to be sent one by one
		for _, b := range blobs {
			bytes += int64(len(b.Data))
			alone[b.ID] = true
		}
		if len(blobs) > 1 && e.API.Bundles() {
			refused, err := e.API.PutBundle(ctx, h, blobs)
			switch {
			case err == nil:
				clear(alone)
				for _, id := range refused {
					alone[id] = true
				}
			case tooMuch(ctx, err):
				p.strain()
			}
		}
		for _, b := range blobs {
			if !alone[b.ID] {
				continue
			}
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			if err := e.putBlobRetry(ctx, b.ID, b.Data); err != nil {
				return 0, fmt.Errorf("upload blob %s: %w", b.ID[:8], err)
			}
		}
		return bytes, nil
	})
}
