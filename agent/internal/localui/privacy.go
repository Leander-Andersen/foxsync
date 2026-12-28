package localui

import (
	"context"
	"net/http"
	"time"
)

// The local app's side of the privacy notice and of the person's own data (DESIGN section 113).
func (s *Server) privacyRoutes(mux *http.ServeMux) {
	call := func(pattern string, fn func(ctx context.Context, w http.ResponseWriter, r *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
			defer cancel()
			if err := fn(ctx, w, r); err != nil {
				s.fail(w, err)
			}
		})
	}
	call("GET /local-api/privacy", func(ctx context.Context, w http.ResponseWriter, _ *http.Request) error {
		e, err := s.engine(ctx)
		if err != nil {
			return err
		}
		p, err := e.API.Privacy(ctx)
		if err == nil {
			writeJSON(w, 200, p)
		}
		return err
	})
	call("POST /local-api/privacy/seen", func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Version int `json:"version"`
		}
		if err := readBody(r, &in); err != nil {
			return bad("%v", err)
		}
		e, err := s.engine(ctx)
		if err != nil {
			return err
		}
		p, err := e.API.PrivacySeen(ctx, in.Version)
		if err == nil {
			writeJSON(w, 200, p)
		}
		return err
	})
	call("GET /local-api/export", func(ctx context.Context, w http.ResponseWriter, _ *http.Request) error {
		e, err := s.engine(ctx)
		if err != nil {
			return err
		}
		data, err := e.API.Export(ctx)
		if err != nil {
			return err
		}
		w.Header().Set("content-type", "application/json")
		w.Header().Set("content-disposition", `attachment; filename="foxsync-my-data.json"`)
		w.Header().Set("cache-control", "no-store")
		_, _ = w.Write(data)
		return nil
	})
}
