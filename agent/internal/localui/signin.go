package localui

// Starting foxsync at sign-in (Windows, DESIGN section 120): the question and the switch.

import (
	"net/http"

	"foxsync/internal/service"
)

func (s *Server) signInRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /local-api/signin", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			On *bool `json:"on"`
		}
		if err := readBody(r, &in); err != nil || in.On == nil {
			s.fail(w, bad("say on: true or false"))
			return
		}
		if s.Opt.SetSignIn == nil {
			writeErr(w, 501, "not_available", "Starting at sign-in cannot be set here.")
			return
		}
		if err := s.Opt.SetSignIn(*in.On); err != nil {
			s.fail(w, bad("%v", err))
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})
}

// signIn is nil where foxsync has no such question (not Windows).
func (s *Server) signIn() *service.SignIn {
	if s.Opt.SignIn == nil {
		return nil
	}
	v := s.Opt.SignIn()
	return &v
}
