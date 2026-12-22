package daemon

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"foxsync/internal/paths"
	"foxsync/internal/state"
)

func TestRunEndsWhenAskedToStop(t *testing.T) {
	dir := t.TempDir()
	st := &state.State{Env: paths.Env{Home: dir, ConfigDir: dir + "/cfg", DataDir: dir + "/data"}}
	var ask atomic.Bool
	d := New(st, Options{Log: io.Discard, Tick: time.Hour, StopRequested: ask.Load, StopSoft: time.Minute})
	done := make(chan error, 1)
	go func() { done <- d.Run(context.Background()) }()
	time.Sleep(300 * time.Millisecond) // waiting, not set up
	ask.Store(true)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still running")
	}
}

// Work in hand is not cut off at once: it gets StopSoft, and is then cancelled.
func TestAStopRequestLetsTheWorkInHandFinish(t *testing.T) {
	d := &Daemon{Opt: Options{StopRequested: func() bool { return true }, StopSoft: 600 * time.Millisecond}}
	d.busy.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	<-d.watchStop(ctx, cancel)
	time.Sleep(200 * time.Millisecond)
	if ctx.Err() != nil {
		t.Fatal("cancelled while work was in hand")
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("never cancelled")
	}
}
