package engine

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/snapshot"
)

// Blob uploads (PF-7): a small worker pool seals and uploads the chunks the server lacks, each PUT
// is retried with backoff on transient failures (PUT of a content-addressed blob is idempotent).

// UploadWorkers is the number of chunks sealed and uploaded at once (a chunk is at most cdc.MaxSize, 2 MiB).
var UploadWorkers = 6

// BlobRetryDelays are the pauses before the 2nd, 3rd... attempt of one PUT (about +-25 % jitter).
// Replaced in tests.
var BlobRetryDelays = []time.Duration{time.Second, 3 * time.Second, 8 * time.Second}

// transientErr: worth another attempt after the HTTP client's own network retries: a 5xx or 429
// answer. A cancelled context or a definite refusal (4xx) never is.
func transientErr(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	var ae *api.APIError
	if _, quota := api.AsQuota(err); quota {
		return false // a quota refusal does not go away by trying again within seconds
	}
	return errors.As(err, &ae) && (ae.Status >= 500 || ae.Status == 429)
}

func (e *Engine) putBlobRetry(ctx context.Context, id string, ct []byte) error {
	return retryTransient(ctx, func() error { return e.API.PutBlob(ctx, id, ct) })
}

// retryTransient runs f, repeating it after the BlobRetryDelays while it fails transiently.
func retryTransient(ctx context.Context, f func() error) error {
	var err error
	for i := 0; ; i++ {
		if err = f(); err == nil || i >= len(BlobRetryDelays) || !transientErr(ctx, err) {
			return err
		}
		d := BlobRetryDelays[i]
		d += time.Duration(float64(d) * (rand.Float64()*0.5 - 0.25))
		select {
		case <-ctx.Done():
			return err
		case <-time.After(d):
		}
	}
}

// uploadRefs seals and uploads every chunk in refs the server reports missing. The manifest is
// built beforehand, so the order in which chunks go up does not matter. A chunk the file index
// vouched for but that cannot be produced any more yields errStaleIndex.
func (e *Engine) uploadRefs(ctx context.Context, refs []snapshot.ChunkRef, missing map[string]bool) error {
	var todo []snapshot.ChunkRef
	for _, r := range refs {
		if missing[r.ID] {
			todo = append(todo, r)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan int)
	errs := make([]error, len(todo))
	var wg sync.WaitGroup
	for w := 0; w < max(1, min(UploadWorkers, len(todo))); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if errs[i] = e.uploadOne(ctx, todo[i]); errs[i] != nil {
					cancel()
				}
			}
		}()
	}
	for i := range todo {
		select {
		case jobs <- i:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(jobs)
	wg.Wait()
	// the first error in chunk order (a cancelled sibling is not the cause)
	var first error
	for _, err := range errs {
		if err == nil {
			continue
		}
		if errors.Is(err, errStaleIndex) {
			return err
		}
		if first == nil || (errors.Is(first, context.Canceled) && !errors.Is(err, context.Canceled)) {
			first = err
		}
	}
	return first
}

func (e *Engine) uploadOne(ctx context.Context, r snapshot.ChunkRef) error {
	pt, err := r.Read()
	if err != nil {
		if r.Reused {
			return errStaleIndex
		}
		return err
	}
	if e.Keys.BlobID(pt) != r.ID {
		if r.Reused {
			return errStaleIndex
		}
		return errors.New("staged file changed while uploading")
	}
	ct, err := e.Keys.SealBlob(pt)
	if err != nil {
		return err
	}
	if err := e.putBlobRetry(ctx, r.ID, ct); err != nil {
		return fmt.Errorf("upload blob %s: %w", r.ID[:8], err)
	}
	return nil
}
