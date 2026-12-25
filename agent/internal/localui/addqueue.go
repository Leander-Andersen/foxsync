package localui

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/engine"
	"foxsync/internal/textsafe"
)

// The "Add <profile> to <browser>" queue (CLI: foxsync variant create, run once per profile). It lives here, in the
// agent's GUI server, and not in the page, so a reload (or a second window) shows the same list and the same progress.
// Items run one after another, because they all write the same profiles.ini / Profile Groups store.

const (
	qWaiting = "waiting"
	qWorking = "working"
	qDone    = "done"
	qFailed  = "failed"
)

type addItem struct {
	ID        int    `json:"id"`
	LogicalID string `json:"logical_id"`
	Name      string `json:"name"`
	Family    string `json:"family"`
	State     string `json:"state"`
	// Line is the latest progress line of a running job.
	Line  string `json:"line"`
	Error string `json:"error,omitempty"`
	// Notes: what is left for the person to do after a finished add (add-ons to sign in to).
	Notes []string `json:"notes,omitempty"`
}

type addQueue struct {
	mu       sync.Mutex
	items    []*addItem
	seq      int
	finished int // jobs that ended (done or failed); a page reloads its local data when this changes
	running  bool
}

func (q *addQueue) active() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, i := range q.items {
		if i.State == qWaiting || i.State == qWorking {
			return true
		}
	}
	return false
}

func (q *addQueue) snapshot() map[string]any {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]addItem, 0, len(q.items))
	for _, i := range q.items {
		out = append(out, *i)
	}
	return map[string]any{"items": out, "finished": q.finished}
}

// enqueue adds the item and returns false when the same profile + browser is already waiting or running. A finished
// or failed earlier try for the same pair is replaced.
func (q *addQueue) enqueue(logicalID, name, family string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	keep := q.items[:0:0]
	for _, i := range q.items {
		if i.LogicalID == logicalID && i.Family == family {
			if i.State == qWaiting || i.State == qWorking {
				return false
			}
			continue
		}
		keep = append(keep, i)
	}
	q.seq++
	q.items = append(keep, &addItem{ID: q.seq, LogicalID: logicalID, Name: name, Family: family, State: qWaiting})
	return true
}

func (q *addQueue) retry(id int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, i := range q.items {
		if i.ID == id && i.State == qFailed {
			i.State, i.Line, i.Error, i.Notes = qWaiting, "", "", nil
			return true
		}
	}
	return false
}

// remove cancels an item that has not started, or dismisses a finished or failed one. A running one stays.
func (q *addQueue) remove(id int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for n, i := range q.items {
		if i.ID == id && i.State != qWorking {
			q.items = append(q.items[:n:n], q.items[n+1:]...)
			return true
		}
	}
	return false
}

func (q *addQueue) clearFinished() {
	q.mu.Lock()
	defer q.mu.Unlock()
	keep := q.items[:0:0]
	for _, i := range q.items {
		if i.State == qWaiting || i.State == qWorking {
			keep = append(keep, i)
		}
	}
	q.items = keep
}

func (q *addQueue) next() *addItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, i := range q.items {
		if i.State == qWaiting {
			i.State, i.Line = qWorking, "Starting…"
			return i
		}
	}
	// No work left. The worker stops in the same critical section that found the queue empty: an enqueue or retry
	// after this point sees running == false and starts a new worker (otherwise its item would wait for nobody).
	q.running = false
	return nil
}

func (q *addQueue) update(i *addItem, f func(*addItem)) {
	q.mu.Lock()
	defer q.mu.Unlock()
	f(i)
}

// start runs the worker unless one runs already.
func (s *Server) startAddQueue() {
	q := &s.addq
	q.mu.Lock()
	if q.running {
		q.mu.Unlock()
		return
	}
	q.running = true
	q.mu.Unlock()
	s.jobs.wg.Add(1)
	go func() {
		defer s.jobs.wg.Done()
		for {
			it := q.next()
			if it == nil {
				return
			}
			run := s.addRun
			if run == nil {
				run = s.runAdd
			}
			err := run(it)
			q.update(it, func(i *addItem) {
				i.Line = ""
				if err != nil {
					_, e := mapErr(err)
					i.State, i.Error = qFailed, e.Message
				} else {
					i.State = qDone
				}
				q.finished++
			})
		}
	}()
}

func (s *Server) runAdd(it *addItem) error {
	s.opMu.Lock() // one mutating operation at a time, like every other job
	defer s.opMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	e, err := s.engine(ctx)
	if err != nil {
		return err
	}
	s.addq.update(it, func(i *addItem) { i.Line = "Creating the " + i.Family + " variant" })
	out, err := s.createVariant(ctx, e, it.LogicalID, it.Family)
	if err == nil {
		notes, _ := out["sign_in"].([]string)
		s.addq.update(it, func(i *addItem) { i.Notes = notes })
	}
	return err
}

// createVariant is what POST /local-api/variant and the queue both run.
func (s *Server) createVariant(ctx context.Context, e *engine.Engine, logicalID, family string) (map[string]any, error) {
	if !api.ValidULID(logicalID) || !validFamily(family) {
		return nil, bad("invalid profile or browser")
	}
	res, err := e.CreateVariant(ctx, logicalID, family, "")
	if err != nil {
		return nil, err
	}
	_ = e.ReportVariants(ctx)
	return map[string]any{"created": res.Created, "path": res.Mapping.Path, "warnings": res.Warnings, "sign_in": res.SignIn}, nil
}

func (s *Server) queueRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /local-api/queue", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.addq.snapshot())
	})
	type addIn struct {
		LogicalID string `json:"logical_id"`
		Name      string `json:"name"`
		Family    string `json:"family"`
	}
	mux.HandleFunc("POST /local-api/queue", func(w http.ResponseWriter, r *http.Request) {
		var in addIn
		if err := readBody(r, &in); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		if !api.ValidULID(in.LogicalID) || !validFamily(in.Family) {
			s.fail(w, bad("invalid profile or browser"))
			return
		}
		if len(in.Name) > 200 {
			in.Name = textsafe.Cut(in.Name, 200)
		}
		if _, err := s.engine(r.Context()); err != nil {
			s.fail(w, err)
			return
		}
		queued := s.addq.enqueue(in.LogicalID, in.Name, in.Family)
		if queued {
			s.startAddQueue()
		}
		writeJSON(w, 202, map[string]any{"queued": queued})
	})
	type idIn struct {
		ID int `json:"id"`
	}
	mux.HandleFunc("POST /local-api/queue/{id}/retry", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("id"))
		ok := s.addq.retry(id)
		if ok {
			s.startAddQueue()
		}
		writeJSON(w, 200, map[string]any{"ok": ok})
	})
	mux.HandleFunc("POST /local-api/queue/{id}/remove", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("id"))
		writeJSON(w, 200, map[string]any{"ok": s.addq.remove(id)})
	})
	mux.HandleFunc("POST /local-api/queue/clear", func(w http.ResponseWriter, r *http.Request) {
		s.addq.clearFinished()
		writeJSON(w, 200, map[string]any{"ok": true})
	})
}

// busy: a job runs or an add is queued. The server does not shut down or hand over while busy.
func (s *Server) busy() bool { return s.jobs.running() || s.addq.active() }
