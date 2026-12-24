package snapshot

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"runtime"
	"slices"
	"sync"

	"foxsync/internal/cdc"
	"foxsync/internal/crypt"
)

// Work on several cores (DESIGN section 79). Half of the cores at most: the owner may be using the computer.
func cores() int { return max(1, min(8, runtime.GOMAXPROCS(0)/2)) }

// group runs jobs, cores() at once, and keeps the first error.
type group struct {
	slots chan struct{}
	wg    sync.WaitGroup
	mu    sync.Mutex
	err   error
}

func newGroup() *group { return &group{slots: make(chan struct{}, cores())} }

func (g *group) failed() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.err
}

// do waits for a free core and starts f; after an error nothing more is started.
func (g *group) do(f func() error) {
	g.slots <- struct{}{}
	if g.failed() != nil {
		<-g.slots
		return
	}
	g.wg.Add(1)
	go func() {
		defer func() { <-g.slots; g.wg.Done() }()
		if err := f(); err != nil {
			g.mu.Lock()
			if g.err == nil {
				g.err = err
			}
			g.mu.Unlock()
		}
	}()
}

func (g *group) wait() error {
	g.wg.Wait()
	return g.failed()
}

// hashAll cuts the staged files into chunks and fills in Chunks and Lens: several files at a time, and the chunk ids,
// the expensive part, of one file on several cores, so one large database profits as much as many files.
func hashAll(files map[string]*StagedFile, keys *crypt.Keys) error {
	g := newGroup()
	spare := sync.Pool{New: func() any { return new([]byte) }} // copies of the chunks being hashed
	bufs := sync.Pool{New: func() any { return new([]byte) }}  // read buffers, not one for each file (PF-2)
	cut := func(rel string, f *StagedFile) error {
		Stats.Hashed.Add(1)
		fh, err := os.Open(f.StagePath)
		if err != nil {
			return err
		}
		defer fh.Close()
		buf := bufs.Get().(*[]byte)
		defer bufs.Put(buf)
		ck := cdc.New(fh, f.Size, *buf) // content-defined chunks (PF-6)
		defer func() { *buf = ck.Buffer() }()
		var off int64
		var ids []*string
		var hashing sync.WaitGroup
		defer hashing.Wait()
		f.Lens = nil
		for {
			b, err := ck.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			id, c := new(string), spare.Get().(*[]byte)
			*c = append((*c)[:0], b...)
			ids, f.Lens = append(ids, id), append(f.Lens, len(b))
			off += int64(len(b))
			hashing.Add(1)
			g.do(func() error {
				defer hashing.Done()
				*id = keys.BlobID(*c)
				spare.Put(c)
				return nil // so nothing given to g is ever left out
			})
		}
		if off != f.Size {
			return fmt.Errorf("staged size mismatch for %s", rel)
		}
		hashing.Wait()
		f.Chunks = make([]string, 0, len(ids))
		for _, id := range ids {
			f.Chunks = append(f.Chunks, *id)
		}
		return nil
	}
	rels := slices.Sorted(maps.Keys(files))
	return inOrder(len(rels), func(i int) (struct{}, error) { return struct{}{}, cut(rels[i], files[rels[i]]) },
		func(int, struct{}) error { return nil }, nil)
}

// opening limits the blobs being opened at the same time in the whole process.
var opening = make(chan struct{}, cores())

// Opening waits for its turn to open a blob and returns what ends it. One blob can unpack to 128 MiB.
func Opening() (done func()) {
	opening <- struct{}{}
	return func() { <-opening }
}

// EachBlob hands the blobs to use in order and reads ahead: opening one (decrypt, decompress, check) takes longer than
// writing it.
func EachBlob(ids []string, read func(id string) ([]byte, error), use func([]byte) error) error {
	return inOrder(len(ids), func(i int) ([]byte, error) {
		opening <- struct{}{}
		defer func() { <-opening }()
		return read(ids[i])
	}, func(_ int, b []byte) error { return use(b) }, nil)
}

// inOrder prepares n things side by side, cores() ahead at most, and finishes them one by one in order. After the first
// error nothing more is finished; what was prepared for nothing goes to drop. All work is over when it returns.
func inOrder[T any](n int, prepare func(i int) (T, error), finish func(i int, v T) error, drop func(v T)) error {
	type made struct {
		v   T
		err error
	}
	var first error
	var queue []chan made
	started := 0
	for i := 0; i < n; i++ {
		for ; first == nil && started < n && started < i+cores(); started++ {
			c, at := make(chan made, 1), started
			queue = append(queue, c)
			if n == 1 {
				v, err := prepare(at)
				c <- made{v, err}
				continue
			}
			go func() {
				v, err := prepare(at)
				c <- made{v, err}
			}()
		}
		if len(queue) == 0 {
			break
		}
		m := <-queue[0]
		queue = queue[1:]
		switch {
		case first != nil:
			if m.err == nil && drop != nil {
				drop(m.v)
			}
		case m.err != nil:
			first = m.err
		default:
			first = finish(i, m.v)
		}
	}
	return first
}
