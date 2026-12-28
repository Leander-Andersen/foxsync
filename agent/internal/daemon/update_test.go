package daemon

import (
	"bytes"
	"context"
	"errors"
	"net/url"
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

func bptr(b bool) *bool { return &b }

// automatic installs off (account setting): the daily check only records "update available", nothing is installed
func TestAutoUpdateOffRecordsButDoesNotInstall(t *testing.T) {
	d, e, log, _ := updDaemon(t, true)
	if err := d.St.SaveSyncSettings(state.SyncSettingsCache{AutoUpdate: bptr(false)}); err != nil {
		t.Fatal(err)
	}
	installs, restarts := 0, 0
	d.Opt.AutoUpdate = func(context.Context) (bool, string, error) { installs++; return true, "x", nil }
	d.Opt.CheckUpdate = func(context.Context) (string, bool, error) { return "0.0.2", true, nil }
	d.Opt.Restart = func(func(string, ...any)) { restarts++ }
	d.maybeUpdate(context.Background(), e)
	if installs != 0 || restarts != 0 {
		t.Fatalf("installed while off: installs=%d restarts=%d log=%s", installs, restarts, log)
	}
	p := d.St.LoadPendingUpdate("0.0.1")
	if p == nil || p.Version != "0.0.2" || p.PolicyOff {
		t.Fatalf("pending=%+v log=%s", p, log)
	}
	if !strings.Contains(log.String(), "update available") {
		t.Fatalf("log=%s", log)
	}
	// up to date again: the note is cleared on the next check
	_ = os.Remove(d.updateStamp())
	d.Opt.CheckUpdate = func(context.Context) (string, bool, error) { return "0.0.1", false, nil }
	d.maybeUpdate(context.Background(), e)
	if d.St.LoadPendingUpdate("0.0.1") != nil {
		t.Fatal("note not cleared")
	}
}

// the device override beats the account setting, in both directions
func TestAutoUpdateDeviceOverride(t *testing.T) {
	d, e, _, _ := updDaemon(t, true)
	_ = d.St.SaveSyncSettings(state.SyncSettingsCache{AutoUpdate: bptr(false)})
	_ = d.St.SetDeviceAutoUpdate(state.DeviceAlways)
	installs := 0
	d.Opt.AutoUpdate = func(context.Context) (bool, string, error) { installs++; return true, "0.0.1 -> 0.0.2", nil }
	d.Opt.CheckUpdate = func(context.Context) (string, bool, error) {
		t.Fatal("must install, not only look")
		return "", false, nil
	}
	d.Opt.Restart = func(func(string, ...any)) {}
	_ = d.St.SetPendingUpdate(&state.PendingUpdate{Version: "0.0.2"})
	d.maybeUpdate(context.Background(), e)
	if installs != 1 {
		t.Fatalf("always: installs=%d", installs)
	}
	if d.St.LoadPendingUpdate("0.0.1") != nil {
		t.Fatal("note must be cleared after the install")
	}
	// never, with the account on
	d2, e2, _, _ := updDaemon(t, true)
	_ = d2.St.SaveSyncSettings(state.SyncSettingsCache{AutoUpdate: bptr(true)})
	_ = d2.St.SetDeviceAutoUpdate(state.DeviceNever)
	d2.Opt.AutoUpdate = func(context.Context) (bool, string, error) { t.Fatal("never means never"); return true, "", nil }
	d2.Opt.CheckUpdate = func(context.Context) (string, bool, error) { return "0.0.2", true, nil }
	d2.maybeUpdate(context.Background(), e2)
	if d2.St.LoadPendingUpdate("0.0.1") == nil {
		t.Fatal("never: the update must still be reported")
	}
}

// the server policy is a hard off: it wins over a device "always"; the update is still reported (policy flag set)
func TestAutoUpdatePolicyOffBeatsDeviceAlways(t *testing.T) {
	d, e, log, _ := updDaemon(t, false)
	_ = d.St.SetDeviceAutoUpdate(state.DeviceAlways)
	_ = d.St.SaveSyncSettings(state.SyncSettingsCache{AutoUpdate: bptr(true)})
	d.Opt.AutoUpdate = func(context.Context) (bool, string, error) {
		t.Fatal("policy off must never install")
		return true, "", nil
	}
	d.Opt.CheckUpdate = func(context.Context) (string, bool, error) { return "0.0.2", true, nil }
	d.maybeUpdate(context.Background(), e)
	p := d.St.LoadPendingUpdate("0.0.1")
	if p == nil || !p.PolicyOff || !strings.Contains(log.String(), "auto_update=false") {
		t.Fatalf("pending=%+v log=%s", p, log)
	}
}

// turning automatic installs on while an update waits installs it at the next look, not tomorrow
func TestAutoUpdateTurnedOnInstallsWaitingUpdate(t *testing.T) {
	d, e, _, _ := updDaemon(t, true)
	_ = d.St.SaveSyncSettings(state.SyncSettingsCache{AutoUpdate: bptr(false)})
	installs := 0
	d.Opt.AutoUpdate = func(context.Context) (bool, string, error) { installs++; return true, "0.0.1 -> 0.0.2", nil }
	d.Opt.CheckUpdate = func(context.Context) (string, bool, error) { return "0.0.2", true, nil }
	d.Opt.Restart = func(func(string, ...any)) {}
	d.maybeUpdate(context.Background(), e) // off: records
	d.maybeUpdate(context.Background(), e) // still off, stamp fresh: nothing
	if installs != 0 {
		t.Fatal("installed while off")
	}
	_ = d.St.SaveSyncSettings(state.SyncSettingsCache{AutoUpdate: bptr(true)}) // the web app switched it on
	d.maybeUpdate(context.Background(), e)
	if installs != 1 {
		t.Fatalf("installs=%d", installs)
	}
}

func TestReplacedBinaryRestartsTheDaemon(t *testing.T) {
	d, _, log, _ := updDaemon(t, true)
	replaced, restarts := false, 0
	d.Opt.BinaryReplaced = func() bool { return replaced }
	d.Opt.Restart = func(func(string, ...any)) { restarts++ }
	d.checkBinary()
	if restarts != 0 {
		t.Fatal("restarted although the binary is unchanged")
	}
	replaced = true
	d.checkBinary()
	if restarts != 1 || !strings.Contains(log.String(), "program file was replaced") {
		t.Fatalf("restarts=%d log=%s", restarts, log)
	}
	d.checkBinary() // the restart is asynchronous under systemd: do not ask again straight away
	if restarts != 1 {
		t.Fatalf("asked again within 30 s: %d", restarts)
	}
	d.restartAt = time.Now().Add(-time.Minute)
	d.checkBinary()
	if restarts != 2 {
		t.Fatalf("no retry after 30 s: %d", restarts)
	}
	// no restart hook (tests): never acts
	d2 := New(d.St, Options{Log: log, BinaryReplaced: func() bool { return true }})
	d2.checkBinary()
}

// A connection that breaks once must not leave a computer on the old version until tomorrow; a fault that comes back the
// same way (a bad signature) must not be tried again and again.
func TestFailedUpdateIsTriedAgain(t *testing.T) {
	offline := &url.Error{Op: "Get", URL: "https://example.org", Err: errors.New("connection refused")}
	for _, c := range []struct {
		name  string
		err   error
		again bool
	}{
		{"offline", offline, true},
		{"server fault", errors.New("GET manifest.json: HTTP 503"), true},
		{"bad signature", errors.New("the signature does not match"), false},
		{"not found", errors.New("GET manifest.json: HTTP 404"), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, e, _, _ := updDaemon(t, true)
			calls := 0
			d.Opt.AutoUpdate = func(context.Context) (bool, string, error) {
				calls++
				if calls == 1 {
					return false, "", c.err
				}
				return false, "up to date", nil
			}
			d.maybeUpdate(context.Background(), e)
			d.maybeUpdate(context.Background(), e)
			if calls != 1 {
				t.Fatalf("tried again at once: %d calls", calls)
			}
			if d.updateRetry.IsZero() == c.again {
				t.Fatalf("again = %v, want %v", !d.updateRetry.IsZero(), c.again)
			}
			if !c.again {
				return
			}
			if w := time.Until(d.updateRetry); w < 9*time.Minute || w > 10*time.Minute {
				t.Fatalf("waits %v, want 10 minutes", w)
			}
			d.updateRetry = time.Now().Add(-time.Second)
			d.maybeUpdate(context.Background(), e)
			d.maybeUpdate(context.Background(), e)
			if calls != 2 || !d.updateRetry.IsZero() || d.updateFails != 0 {
				t.Fatalf("after a good check: %d calls, retry %v, fails %d", calls, d.updateRetry, d.updateFails)
			}
		})
	}
	if w, _ := updateRetryWait(offline, 50); w != 3*time.Hour {
		t.Fatalf("the wait grows to %v, want 3 hours", w)
	}
}
