package daemon

import (
	"context"
	"errors"
	"time"

	"foxsync/internal/diag"
)

// The background sync's side of the diagnostics module (DESIGN section 101).

// diagFailed records a failure outside a profile's steps (those record themselves, in the engine).
func (d *Daemon) diagFailed(step diag.Step, err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	code := diag.Classify(err)
	if step == diag.StepUpdateCheck || step == diag.StepUpdateInstall {
		code = diag.ClassifyUpdate(err)
	}
	diag.For(d.St).Record(diag.Obs{Step: step, Code: code})
}

// diagSend sends what waits. It is called between two rounds and does nothing most of the time (see
// diag.Recorder.Flush). The request runs beside the background sync, one at a time, so a server that does not answer it
// holds nothing up; it gets ten seconds. Run and an update wait for it (diagWait): a login token renewed for the request
// must be saved (api.accessToken does that).
func (d *Daemon) diagSend(ctx context.Context) {
	r := diag.For(d.St)
	r.Watch()
	if d.eng == nil || ctx.Err() != nil || d.localHold() || !d.diagBusy.CompareAndSwap(false, true) {
		return
	}
	client := d.eng.API
	d.diagWait.Add(1)
	go func() {
		defer d.diagWait.Done()
		defer d.diagBusy.Store(false)
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		r.Flush(ctx, client)
	}()
}
