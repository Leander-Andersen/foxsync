package localui

import (
	"context"
	"net/http"
	"time"

	"foxsync/internal/diag"
)

// The local app's side of the diagnostics module (DESIGN section 101).
func (s *Server) diagRoutes(mux *http.ServeMux) {
	// the server's answer is asked each time; a server that cannot be reached leaves what is known here
	mux.HandleFunc("GET /local-api/diag", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		rec := diag.For(s.St)
		e, err := s.engine(ctx)
		if err != nil {
			writeJSON(w, 200, rec.Cached())
			return
		}
		st, _ := rec.Refresh(ctx, e.API)
		writeJSON(w, 200, st)
	})
	mux.HandleFunc("PUT /local-api/diag/choice", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			On       *bool `json:"on"`
			Detailed bool  `json:"detailed"`
			Decline  bool  `json:"decline"` // no to the administrator's request; the answer stays
		}
		if err := readBody(r, &in); err != nil || in.On == nil && !in.Decline {
			s.fail(w, bad("say on or off"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		e, err := s.engine(ctx)
		if err != nil {
			s.fail(w, err)
			return
		}
		rec := diag.For(s.St)
		var st diag.Status
		switch {
		case in.Decline:
			st, err = rec.Decline(ctx, e.API)
		case !*in.On:
			st, err = rec.SetLevel(ctx, e.API, diag.LevelOff)
		case in.Detailed:
			st, err = rec.SetLevel(ctx, e.API, diag.LevelDetailed)
		default:
			st, err = rec.SetLevel(ctx, e.API, diag.LevelErrors)
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, 200, st)
	})
}
