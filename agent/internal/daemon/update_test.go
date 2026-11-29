package daemon

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"foxsync/internal/engine"
	"foxsync/internal/policy"
	"foxsync/internal/release"
	"foxsync/internal/state"
)

func updDaemon(t *testing.T, autoUpdate bool) (*Daemon, *engine.Engine, *bytes.Buffer, *[]string) {
	t.Helper()
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(st.Env.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pol := policy.Embedded()
	pol.AutoUpdate = &autoUpdate
	var log bytes.Buffer
	var calls []string
	d := New(st, Options{Log: &log, Version: "0.0.1"})
	return d, &engine.Engine{Pol: pol}, &log, &calls
}

func TestAutoUpdateRunsOncePerDayAndRestarts(t *testing.T) {
	d, e, log, _ := updDaemon(t, true)
	runs, restarts := 0, 0
	d.Opt.AutoUpdate = func(context.Context) (bool, string, error) { runs++; return true, "0.0.1 -> 0.0.2", nil }
	d.Opt.Restart = func(func(string, ...any)) { restarts++ }
	d.maybeUpdate(context.Background(), e)
	d.maybeUpdate(context.Background(), e) // within 24h: no second check
	if runs != 1 || restarts != 1 || !strings.Contains(log.String(), "agent updated") {
		t.Fatalf("runs=%d restarts=%d log=%s", runs, restarts, log)
	}
	// the stamp survives a daemon restart; an old stamp allows a new check
	d2 := New(d.St, Options{Log: log, AutoUpdate: d.Opt.AutoUpdate, Restart: d.Opt.Restart})
	d2.maybeUpdate(context.Background(), e)
	if runs != 1 {
		t.Fatal("stamp ignored after restart")
	}
	old := time.Now().Add(-25 * time.Hour)
	_ = os.WriteFile(d.updateStamp(), []byte(strings.TrimSpace(old.Format("2006"))+"\n"), 0o600) // epoch-ish: long ago
	d2.maybeUpdate(context.Background(), e)
	if runs != 2 {
		t.Fatalf("runs=%d", runs)
	}
}

func TestAutoUpdatePolicyOffStopsRollout(t *testing.T) {
	d, e, log, _ := updDaemon(t, false)
	runs := 0
	d.Opt.AutoUpdate = func(context.Context) (bool, string, error) { runs++; return true, "x", nil }
	d.maybeUpdate(context.Background(), e)
	if runs != 0 || !strings.Contains(log.String(), "auto_update=false") {
		t.Fatalf("runs=%d log=%s", runs, log)
	}
}

func TestAutoUpdatePlaceholderKeyDisablesItself(t *testing.T) {
	d, e, log, _ := updDaemon(t, true)
	runs := 0
	d.Opt.AutoUpdate = func(context.Context) (bool, string, error) { runs++; return false, "", release.ErrPlaceholderKey }
	d.maybeUpdate(context.Background(), e)
	if d.Opt.AutoUpdate != nil || !strings.Contains(log.String(), "signing key is not configured") {
		t.Fatalf("log=%s", log)
	}
}

func TestAutoUpdateFailureIsLoggedNotFatal(t *testing.T) {
	d, e, log, _ := updDaemon(t, true)
	restarts := 0
	d.Opt.AutoUpdate = func(context.Context) (bool, string, error) { return false, "", errors.New("signature invalid") }
	d.Opt.Restart = func(func(string, ...any)) { restarts++ }
	d.maybeUpdate(context.Background(), e)
	if restarts != 0 || !strings.Contains(log.String(), "update check failed") {
		t.Fatalf("log=%s", log)
	}
}
