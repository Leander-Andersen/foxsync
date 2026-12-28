package doctor

import (
	"slices"

	"foxsync/internal/health"
)

// checkHealth adds what the health check (the tray, the pages and the server's view) knows and the other checks do not
// look at: the program files and the last update.
func (r *run) checkHealth() {
	rep := health.Check(health.Env{St: r.env.St, Exe: r.env.Exe, Version: r.env.Version, GOOS: r.env.GOOS, Now: r.env.Now, VersionOf: r.env.VersionOf,
		Autostart: r.env.Autostart, IsDaemon: true})
	// a missing program file has its own check (install.binary_path, the windowless program)
	own := []string{health.ProgramMismatch, health.UpdateFailed, health.UpdateWaiting}
	for _, p := range rep.Problems {
		if !slices.Contains(own, p.Code) {
			continue
		}
		if p.Level == health.Broken {
			r.fail("health."+p.Code, GInstall, "", p.Text, p.Fix)
		} else {
			r.warn("health."+p.Code, GInstall, "", p.Text, p.Fix)
		}
	}
}
