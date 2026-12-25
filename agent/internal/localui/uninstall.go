package localui

import (
	"context"
	"errors"
	"net/http"
	"time"

	"foxsync/internal/state"
)

// farewell: how long the server waits for the page to fetch the result of an uninstall before it leaves anyway.
const farewell = time.Minute

func (s *Server) gone() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.removed }

// Forgotten says that foxsync was uninstalled with its settings and keys, which must not be written again.
func (s *Server) Forgotten() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.removed && s.forgotten }

func (s *Server) uninstall(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Forget bool `json:"forget"`
	}
	if err := readBody(r, &in); err != nil {
		s.fail(w, bad("%v", err))
		return
	}
	if s.Opt.Uninstall == nil {
		s.fail(w, errors.New("not available"))
		return
	}
	s.mu.Lock()
	busy := s.removing
	s.removing = true
	s.mu.Unlock()
	if busy {
		s.fail(w, bad("foxsync is already being removed"))
		return
	}
	id := s.jobs.start("uninstall", &s.opMu, func(ctx context.Context, p progress) (any, error) {
		s.onb.Stop()
		res, err := s.Opt.Uninstall(ctx, in.Forget, p)
		s.mu.Lock()
		s.removing, s.removed, s.forgotten = err == nil, err == nil, in.Forget
		s.mu.Unlock()
		if err == nil {
			time.AfterFunc(farewell, func() { s.markStop(false); s.Stop() })
		}
		return res, err
	})
	writeJSON(w, 202, map[string]any{"job": id})
}

// StopRunning ends the local page server of this user, if one runs.
func StopRunning(st *state.State) {
	if sess, err := st.LoadUISession(); err == nil && Alive(sess) {
		stopServer(sess)
	}
}
