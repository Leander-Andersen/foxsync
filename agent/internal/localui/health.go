package localui

import (
	"context"
	"net/http"
	"os"

	"foxsync/internal/health"
	"foxsync/internal/selfrepair"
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
		if f := s.Opt.SelfRepair; f != nil {
			points := f(ctx, func(line string) { p(line) })
			return struct {
				health.Report
				Points []selfrepair.Point `json:"points"`
			}{health.Check(s.healthEnv()), points}, nil
		}
		return health.Repair(ctx, s.healthEnv(), func(line string) { p(line) })
	})
	writeJSON(w, 202, map[string]any{"job": id})
}

// ComputerInfo is what the page of Repair and Remove offers.
type ComputerInfo struct {
	Installed bool `json:"installed"` // the person has a foxsync of their own
	Package   bool `json:"package"`   // this page is served by the program of the computer-wide package
}

func (s *Server) computer(w http.ResponseWriter, r *http.Request) {
	v := ComputerInfo{Installed: true}
	if s.Opt.Computer != nil {
		v = s.Opt.Computer()
	}
	writeJSON(w, 200, v)
}

// starterAlso: what the page of the computer-wide program may do besides installing, on the systems where it repairs and
// removes (both are unset on Windows).
func (s *Server) starterAlso(path string) bool {
	switch path {
	case "/local-api/repair":
		return s.Opt.SelfRepair != nil
	case "/local-api/uninstall", "/local-api/recovery-key":
		return s.Opt.Uninstall != nil
	}
	return false
}
