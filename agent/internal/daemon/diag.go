package daemon

import (
	"context"
	"time"

	"foxsync/internal/diag"
)

// The background sync's side of the diagnostics module (DESIGN section 101).

// diagFailed records a failure outside a profile's steps (those record themselves, in the engine).
func (d *Daemon) diagFailed(step diag.Step, err error) {
	if err == nil || context.Canceled == err {
		return
	}
	diag.For(d.St).Record(diag.Obs{Step: step, Code: diag.Classify(err)})
}

// diagSend sends what waits. It runs between two rounds, never inside a sync, does nothing most of the time (see
// diag.Recorder.Flush) and gives the server ten seconds.
func (d *Daemon) diagSend(ctx context.Context) {
	if d.eng == nil || ctx.Err() != nil || d.localHold() {
		return
	}
	// not cut short by a stop: a login token renewed for this request must be saved (api.accessToken does that)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	diag.For(d.St).Flush(ctx, d.eng.API)
}
