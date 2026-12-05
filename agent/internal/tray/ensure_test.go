package tray

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestMaybeEnsureIsRateLimited(t *testing.T) {
	var calls atomic.Int32
	r := &runner{o: Options{EnsureDaemon: func() { calls.Add(1) }, EnsureEvery: time.Hour}, started: time.Now().Add(-2 * time.Hour)}
	wait := func(n int32) {
		t.Helper()
		for i := 0; i < 200 && calls.Load() != n; i++ {
			time.Sleep(5 * time.Millisecond)
		}
		if got := calls.Load(); got != n {
			t.Fatalf("calls = %d, want %d", got, n)
		}
	}
	r.maybeEnsure()
	wait(1)
	for i := 0; i < 5; i++ { // every later poll within the hour is a no-op
		r.maybeEnsure()
	}
	time.Sleep(50 * time.Millisecond)
	wait(1)
	r.lastEnsure = time.Now().Add(-2 * time.Hour)
	r.maybeEnsure()
	wait(2)
}

func TestMaybeEnsureWaitsAfterStart(t *testing.T) {
	var calls atomic.Int32
	r := &runner{o: Options{EnsureDaemon: func() { calls.Add(1) }, EnsureEvery: time.Hour}, started: time.Now()}
	r.maybeEnsure() // just started: the login scheduler gets its turn first
	time.Sleep(50 * time.Millisecond)
	if calls.Load() != 0 {
		t.Fatal("must not run right after start")
	}
}
