package daemon

import (
	"testing"
	"time"
)

func TestTickEvery(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "")
	d := New(nil, Options{})
	d.pushEvery, d.pollEvery = 10*time.Minute, 3*time.Minute
	if got := d.tickEvery(true); got != IdleTick {
		t.Errorf("inotify + default tick = %v, want %v", got, IdleTick)
	}
	if got := d.tickEvery(false); got != 5*time.Second {
		t.Errorf("without inotify = %v, want the 5s fallback", got)
	}
	d.pollEvery = 10 * time.Second
	if got := d.tickEvery(true); got != 10*time.Second {
		t.Errorf("never longer than the poll interval, got %v", got)
	}
	e := New(nil, Options{Tick: time.Second})
	if got := e.tickEvery(true); got != time.Second {
		t.Errorf("explicit --tick must win, got %v", got)
	}
	t.Setenv("FOXSYNC_TEST", "1")
	if got := d.tickEvery(true); got != 5*time.Second {
		t.Errorf("test mode keeps the 5s tick, got %v", got)
	}
}
