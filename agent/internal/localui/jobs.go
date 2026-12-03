package localui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// A job is a long operation (sync, restore, create a variant...) that runs in the background while
// the GUI polls for progress.
type job struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	State    string    `json:"state"` // running | done | error
	Progress []string  `json:"progress"`
	Result   any       `json:"result,omitempty"`
	Error    *apiError `json:"error,omitempty"`
	Started  int64     `json:"started"`
	Finished int64     `json:"finished,omitempty"`
	status   int
}

type jobStore struct {
	mu   sync.Mutex
	jobs map[string]*job
	ord  []string
	wg   sync.WaitGroup
}

func newJobStore() *jobStore { return &jobStore{jobs: map[string]*job{}} }

func (js *jobStore) running() bool {
	js.mu.Lock()
	defer js.mu.Unlock()
	for _, j := range js.jobs {
		if j.State == "running" {
			return true
		}
	}
	return false
}

func (js *jobStore) wait(d time.Duration) {
	done := make(chan struct{})
	go func() { js.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
	}
}

type progress func(msg string)

// start runs fn in the background and returns the job id. fn's error is mapped to a clear message.
func (js *jobStore) start(kind string, lock *sync.Mutex, fn func(ctx context.Context, p progress) (any, error)) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	j := &job{ID: hex.EncodeToString(b), Kind: kind, State: "running", Progress: []string{}, Started: time.Now().UnixMilli()}
	js.mu.Lock()
	js.jobs[j.ID] = j
	js.ord = append(js.ord, j.ID)
	for len(js.ord) > 50 {
		if o := js.jobs[js.ord[0]]; o != nil && o.State == "running" {
			break
		}
		delete(js.jobs, js.ord[0])
		js.ord = js.ord[1:]
	}
	js.mu.Unlock()
	js.wg.Add(1)
	go func() {
		defer js.wg.Done()
		lock.Lock() // one mutating operation at a time
		defer lock.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		p := func(msg string) {
			js.mu.Lock()
			if len(j.Progress) < 200 {
				j.Progress = append(j.Progress, msg)
			}
			js.mu.Unlock()
		}
		p("Started")
		res, err := fn(ctx, p)
		js.mu.Lock()
		defer js.mu.Unlock()
		j.Finished = time.Now().UnixMilli()
		if err != nil {
			_, e := mapErr(err)
			j.State, j.Error = "error", &e
			j.Result = res // a partial result (e.g. per-profile sync outcomes) stays visible next to the error
			return
		}
		j.State, j.Result = "done", res
	}()
	return j.ID
}

func (js *jobStore) get(id string) (job, bool) {
	js.mu.Lock()
	defer js.mu.Unlock()
	j, ok := js.jobs[id]
	if !ok {
		return job{}, false
	}
	c := *j
	c.Progress = append([]string(nil), j.Progress...)
	return c, true
}
