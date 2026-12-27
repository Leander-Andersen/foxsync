package tray

import (
	"context"
	"os"
	"testing"
	"time"

	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// Where there is no taskbar the icon library never reports ready and never returns: a stop request ends the tray anyway.
func TestStopRequestEndsATrayThatNeverGotItsIcon(t *testing.T) {
	old := quitWait
	quitWait = 50 * time.Millisecond
	defer func() { quitWait = old }()
	st := &state.State{Env: paths.Env{DataDir: t.TempDir()}}
	hung := make(chan struct{})
	ended := make(chan struct{})
	quits := 0
	go func() {
		serve(context.Background(), st, 10*time.Millisecond, func(func()) { <-hung }, func() { quits++ }, func() { close(hung) })
		close(ended)
	}()
	select {
	case <-ended:
		t.Fatal("ended without being asked")
	case <-time.After(100 * time.Millisecond):
	}
	if err := os.WriteFile(st.DataPath(stopFile), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("still there after the stop request")
	}
	if quits != 1 {
		t.Fatalf("asked the icon to quit %d times", quits)
	}
}

func TestATrayThatQuitsByItselfIsNotGivenUpOn(t *testing.T) {
	st := &state.State{Env: paths.Env{DataDir: t.TempDir()}}
	ctx, cancel := context.WithCancel(context.Background())
	quit := make(chan struct{})
	time.AfterFunc(20*time.Millisecond, cancel)
	serve(ctx, st, time.Hour, func(done func()) { <-quit; done() }, func() { close(quit) }, func() { t.Error("gave up") })
}
