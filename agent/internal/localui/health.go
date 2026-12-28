package localui

import (
	"context"
	"net/http"
	"os"

	"foxsync/internal/health"
)

// The health line of the page and its Repair button. Neither needs the engine: they work when nothing else does.

func (s *Server) healthEnv() health.Env {
	exe := s.Opt.Exe
	if exe == "" {
		exe, _ = os.Executable()
	}
	return health.Env{St: s.St, Exe: exe, Version: s.Opt.Version}
}

func (s *Server) healthView(w http.ResponseWriter, r *http.Request) {
	rep := health.Check(s.healthEnv())
	if s.Opt.InstallFor == nil {
		ctx := context.WithoutCancel(r.Context())
		go health.Tell(ctx, s.St, s.Opt.Version, rep)
	}
	writeJSON(w, 200, rep)
}

func (s *Server) repair(w http.ResponseWriter, r *http.Request) {
	id := s.jobs.start("repair", &s.opMu, func(ctx context.Context, p progress) (any, error) {
		p("Repairing foxsync")
		return health.Repair(ctx, s.healthEnv(), func(line string) { p(line) })
	})
	writeJSON(w, 202, map[string]any{"job": id})
}
