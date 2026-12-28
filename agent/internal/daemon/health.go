package daemon

import (
	"context"
	"os"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/diag"
	"foxsync/internal/engine"
	"foxsync/internal/health"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
)

// What the health check needs from the background sync, and its report to the server (internal/health).

// noteServer remembers since when the server does not answer. Any answer, also a refusal, ends that.
func (d *Daemon) noteServer(err error) {
	away := false
	if err != nil {
		switch c, _ := diag.Classify(err).MarshalText(); string(c) {
		case "offline", "timeout", "server_error":
			away = true
		}
	}
	_ = d.St.UpdateHealth(func(n *state.HealthNote) {
		switch {
		case !away:
			n.ServerFailSince = 0
		case n.ServerFailSince == 0:
			n.ServerFailSince = time.Now().UnixMilli()
		}
	})
}

// noteRoundHealth records that a profile's round failed (err) or went through (nil).
func (d *Daemon) noteRoundHealth(m state.Mapping, err error) {
	_ = d.St.UpdateCopyHealth(m.Key(), func(c *state.CopyHealth) {
		if err == nil {
			c.FailSince, c.Why = 0, ""
			return
		}
		why, _ := diag.Classify(err).MarshalText()
		if c.FailSince == 0 {
			c.FailSince = time.Now().UnixMilli()
		}
		c.Why = string(why)
	})
}

// noteHeld records since when changes have waited for the browser of a profile to close.
func (d *Daemon) noteHeld(m state.Mapping, held bool) {
	_ = d.St.UpdateCopyHealth(m.Key(), func(c *state.CopyHealth) {
		switch {
		case !held:
			c.HeldSince = 0
		case c.HeldSince == 0:
			c.HeldSince = time.Now().UnixMilli()
		}
	})
}

// maybeHealth looks at this computer at most once a minute and tells the server when something changed.
func (d *Daemon) maybeHealth(ctx context.Context, e *engine.Engine) {
	if e == nil || ctx.Err() != nil || d.localHold() || time.Since(d.healthAt) < testknob.Millis("FOXSYNC_TEST_HEALTH_MS", time.Minute) {
		return
	}
	d.healthAt = time.Now()
	exe := d.Opt.Exe
	if exe == "" {
		exe, _ = os.Executable()
	}
	rep := health.Check(health.Env{St: d.St, Exe: exe, Version: d.Opt.Version, IsDaemon: true})
	if err := health.Send(ctx, d.St, e.API, d.Opt.Version, rep); err != nil {
		if api.IsAccountDisabled(err) {
			d.setDisabled(err)
			return
		}
		d.log("warn", "state report failed", "err", err)
	}
}
