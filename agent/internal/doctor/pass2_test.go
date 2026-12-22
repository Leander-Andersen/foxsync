package doctor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"foxsync/internal/platform"
	"foxsync/internal/state"
)

const netErr = `Get "https://sync.example.org/api/profiles": dial tcp: lookup sync.example.org: no such host`

// failed writes one warning about the healthy profile to the log, a minute ago, and makes the device's last sync older.
func failed(r *rig, m state.Mapping, msg string, kv ...string) {
	_ = r.st.SetTime("sync", "device", time.Now().Add(-time.Hour).UnixMilli())
	_ = r.st.SetTime("check", "device", time.Now().Add(-time.Hour).UnixMilli())
	r.log(logLineAt(time.Now().Add(-time.Minute), "warn", msg, append([]string{"profile", m.LogicalID, "family", m.Family}, kv...)...))
}

func stuck(r *rig) bool {
	rep := r.run()
	a, b := r.one(rep, "sync.recent_errors").Status != Pass, r.layerOf(rep, "Work", "shared").Status != Pass
	if a != b {
		r.t.Fatalf("the two disagree:\n%s", dump(rep))
	}
	return a
}

// N1: a recorded good round ends a failure of the kind it repeats; a good poll proves only that polling works.
func TestARecordedGoodRoundEndsAFailure(t *testing.T) {
	for _, c := range []struct {
		msg, good string
		over      bool
	}{
		{"poll failed", "poll", true}, {"poll failed", "push", true}, {"poll failed", "sync", true},
		{"key lookup failed", "poll", true},
		{"push failed", "poll", false}, {"push failed", "push", true}, {"push failed", "sync", true},
		{"push (conflict) failed", "push", true},
		{"sync failed", "poll", false}, {"sync failed", "push", false}, {"sync failed", "sync", true},
		{"sync (conflict) failed", "sync", true}, {"first transfer failed", "sync", true}, {"bookmark apply failed", "push", false},
		{"linked profile was last opened by the other browser", "sync", true},
		{"skipped a.sqlite: cannot be read (x)", "sync", false},
	} {
		t.Run(c.msg+" then "+c.good, func(t *testing.T) {
			r := newRig(t)
			m := r.healthy()
			failed(r, m, c.msg)
			r.st.NoteGood(c.good, m.Key())
			if stuck(r) == c.over {
				t.Fatalf("over=%v expected", c.over)
			}
		})
	}
	t.Run("a good round before the failure, and another profile's, end nothing", func(t *testing.T) {
		r := newRig(t)
		m := r.healthy()
		failed(r, m, "sync failed")
		_ = r.st.SetTime("goodsync", m.Key(), time.Now().Add(-time.Hour).UnixMilli())
		other := m
		other.Path += ".other"
		r.st.NoteGood("sync", other.Key())
		if !stuck(r) {
			t.Fatal("cleared")
		}
	})
}

// N1: recoveries that leave their own line.
func TestRecoveryLines(t *testing.T) {
	for problem, line := range map[string]string{
		"skipped a.sqlite: cannot be read (x)":                                 "file can be read again and is synced: a.sqlite",
		"profile skipped: this device does not have its encryption key; share": "encryption key available; profile syncing again",
		"linked profile was last opened by the other browser":                  "cross-browser flag cleared",
		"could not restore native files after cross-browser use":               "native files restored from the family layer; a backup was taken first",
	} {
		r := newRig(t)
		m := r.healthy()
		at := time.Now().Add(-time.Minute)
		_ = r.st.SetTime("sync", "device", at.Add(-time.Hour).UnixMilli())
		r.log(logLineAt(at, "warn", problem, "profile", m.LogicalID), logLineAt(at.Add(time.Second), "info", line, "profile", m.LogicalID))
		if stuck(r) {
			t.Errorf("%q not got over by %q", problem, line)
		}
	}
	r := newRig(t)
	m := r.healthy()
	at := time.Now().Add(-time.Minute)
	r.log(logLineAt(at, "warn", "skipped b.sqlite: cannot be read (x)", "profile", m.LogicalID), logLineAt(at, "info", "file can be read again and is synced: a.sqlite", "profile", m.LogicalID))
	if !stuck(r) {
		t.Error("another file's recovery ended the warning")
	}
	_ = r.st.SetTime("sync", "device", at.Add(-time.Hour).UnixMilli())
	r.log(logLineAt(at, "error", "the account of this device is disabled by an administrator; syncing is paused"), logLineAt(at, "info", "the account is enabled again; syncing resumed"))
	r.want(r.run(), "sync.recent_errors", Pass)
}

// N1: a request that did not get through, whoever made it, is over once the server was reached again.
func TestNetworkFailuresOfTheComputer(t *testing.T) {
	r := newRig(t)
	r.healthy()
	at := time.Now().Add(-time.Minute)
	_ = r.st.SetTime("sync", "device", at.Add(-time.Hour).UnixMilli())
	_ = r.st.SetTime("check", "device", at.Add(-time.Hour).UnixMilli())
	r.log(logLineAt(at, "warn", "sync settings check failed; keeping the last known settings", "err", netErr))
	r.want(r.run(), "sync.recent_errors", Warn)
	_ = r.st.SetTime("check", "device", time.Now().UnixMilli())
	r.want(r.run(), "sync.recent_errors", Pass)
	r.log(logLineAt(at, "warn", "variant report failed", "err", "the server said no"))
	r.want(r.run(), "sync.recent_errors", Warn)
}

// N1: waking up with the network not there yet is not a failure, and the closed-profile check may take 30 minutes.
func TestWakingWithoutNetwork(t *testing.T) {
	run := func(woke time.Duration, extra ...string) Status {
		r := newRig(t)
		m := r.healthy()
		_ = r.st.SetTime("sync", "device", time.Now().Add(-96*time.Hour).UnixMilli())
		lines := []string{logLineAt(time.Now().Add(-woke), "info", resumedPrefix)}
		for i := 0; i+1 < len(extra); i += 2 {
			lines = append(lines, logLineAt(time.Now(), "warn", extra[i], "profile", m.LogicalID, "err", extra[i+1]))
		}
		r.log(lines...)
		return r.one(r.run(), "sync.last_success").Status
	}
	if s := run(time.Minute, "poll failed", netErr); s != Pass {
		t.Errorf("network not up yet: %s", s)
	}
	if s := run(35 * time.Minute); s != Pass {
		t.Errorf("35 minutes after waking: %s", s)
	}
	if s := run(time.Hour); s != Fail {
		t.Errorf("an hour after waking: %s", s)
	}
	if s := run(time.Minute, "sync failed", "disk full"); s != Fail {
		t.Errorf("a failure that is not the network: %s", s)
	}
}

const resumedPrefix = "resumed after a pause"

// N3: an old refusal is not a present one.
func TestOldRefusalNotes(t *testing.T) {
	quota := func(age, retryIn time.Duration) Status {
		r := newRig(t)
		r.healthy()
		now := time.Now()
		if err := r.st.SaveQuotaNote(&state.QuotaNote{Quota: "storage_bytes", Message: "full", At: now.Add(-age).UnixMilli(), RetryAt: now.Add(retryIn).UnixMilli()}); err != nil {
			t.Fatal(err)
		}
		return r.one(r.run(), "sync.quota").Status
	}
	if s := quota(time.Minute, 14*time.Minute); s != Fail {
		t.Errorf("current: %s", s)
	}
	if s := quota(3*time.Hour, -165*time.Minute); s != Warn {
		t.Errorf("3 hours old: %s", s)
	}
	if s := quota(20*time.Hour, 4*time.Hour); s != Fail {
		t.Errorf("daily limit not yet reset: %s", s)
	}
	if s := quota(26*time.Hour, time.Hour); s != Pass {
		t.Errorf("older than a day: %s", s)
	}
}

// N8: this version refused, and the running program not known.
func TestTooOldOfThisVersionWithTheRunningOneUnknown(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.LockHolder = func(string) (string, bool) { return "", false }
	if err := r.st.SaveQuotaNote(&state.QuotaNote{Quota: "agent_too_old", AgentVersion: r.env.Version, At: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	r.want(r.run(), "install.too_old", Fail)
}

// N4: a background sync removed on purpose is not a fault.
func TestBackgroundSyncRemovedOnPurpose(t *testing.T) {
	for _, lock := range []platform.LockState{platform.LockFree, platform.LockUnknown} {
		r := newRig(t)
		r.healthy()
		r.locks["daemon.lock"] = lock
		r.env.OptedOut = func() bool { return true }
		r.env.Autostart = func() (string, string) { return "", "" }
		_ = os.Remove(r.st.DaemonLogPath())
		rep := r.run()
		x := r.want(rep, "install.background_sync", Pass)
		if x.Unchecked || !strings.Contains(x.Message, "install-service") {
			t.Fatalf("%+v", x)
		}
		r.want(rep, "sync.recent_errors", Pass)
		if rep.ExitCode != 0 {
			t.Fatalf("exit %d\n%s", rep.ExitCode, dump(rep))
		}
		_ = r.st.SetTime("sync", "device", time.Now().Add(-96*time.Hour).UnixMilli())
		r.want(r.run(), "sync.last_success", Warn)
	}
}

// N5: the age of "behind" starts when the browser was closed.
func TestBehindJustAfterTheBrowserClosed(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	r.behind(m, time.Now().Add(-120*time.Hour))
	r.log(logLineAt(time.Now().Add(-5*time.Second), "info", "browser exited; final sync", "profile", m.LogicalID, "family", m.Family))
	if l := r.layerOf(r.run(), "Work", "shared"); l.Status != Pass {
		t.Fatalf("%+v", l)
	}
	r.log(logLineAt(time.Now().Add(-2*time.Hour), "info", "browser exited; final sync", "profile", m.LogicalID, "family", m.Family))
	if l := r.layerOf(r.run(), "Work", "shared"); l.Status != Warn {
		t.Fatalf("%+v", l)
	}
}

// N8: paused, and a profile that has only just been linked.
func TestPausedAndNewlyLinked(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	_ = r.st.SetTime("sync", "device", time.Now().Add(-96*time.Hour).UnixMilli())
	if err := r.st.SetUserPaused(true); err != nil {
		t.Fatal(err)
	}
	r.want(r.run(), "sync.last_success", Pass)
	_ = r.st.SetUserPaused(false)
	r.behind(m, time.Now().Add(-48*time.Hour))
	_ = r.st.SetBase(m.Key(), "common", "")
	if l := r.layerOf(r.run(), "Work", "shared"); l.Status != Pass || !strings.Contains(l.Message, "not been brought in") {
		t.Fatalf("%+v", l)
	}
}

// N8: a later success of a profile ends its problem; it must not come back as a problem of nobody.
func TestALinkedProfilesLineIsNotCountedTwice(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	at := time.Now().Add(-time.Minute)
	_ = r.st.SetTime("sync", "device", at.Add(-time.Hour).UnixMilli())
	r.log(logLineAt(at, "warn", "sync failed", "profile", m.LogicalID), logLineAt(at, "info", "applied remote changes", "profile", m.LogicalID))
	r.want(r.run(), "sync.recent_errors", Pass)
}

type countingTripper struct {
	calls []time.Time
	fn    func(n int) (*http.Response, error)
}

func (c *countingTripper) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls = append(c.calls, time.Now())
	return c.fn(len(c.calls))
}

func exchange(x *exchangeOnce) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://127.0.0.1/api/token", bytes.NewReader([]byte(`{}`)))
	return x.RoundTrip(req)
}

func answer(code int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

// N2, N6 and N8 on the transport itself. A request counts as sent once its headers are written, which a made-up
// transport has to report itself.
func sending(c *countingTripper) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if t := traceOf(req.Context()); t != nil {
			t.WroteHeaders()
		}
		return c.RoundTrip(req)
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExchangeRetry(t *testing.T) {
	if retryPause < 3*time.Second || retryPause > 5*time.Second || exchangeAttempt+retryPause >= time.Minute-10*time.Second {
		t.Fatalf("pause %v", retryPause)
	}
	lost := func(int) (*http.Response, error) { return nil, errors.New("connection reset") }
	t.Run("waits before the retry", func(t *testing.T) {
		c := &countingTripper{fn: lost}
		_, _ = exchange(&exchangeOnce{base: sending(c), pause: 200 * time.Millisecond})
		if len(c.calls) != 2 || c.calls[1].Sub(c.calls[0]) < 190*time.Millisecond {
			t.Fatalf("%v", c.calls)
		}
	})
	t.Run("waits without being told to", func(t *testing.T) {
		c := &countingTripper{fn: lost}
		_, _ = exchange(&exchangeOnce{base: sending(c)})
		if len(c.calls) != 2 || c.calls[1].Sub(c.calls[0]) < 3*time.Second {
			t.Fatalf("%v", c.calls)
		}
	})
	t.Run("after a lost exchange the token is never sent again", func(t *testing.T) {
		c := &countingTripper{fn: lost}
		x := &exchangeOnce{base: sending(c), pause: time.Millisecond}
		_, _ = exchange(x)
		_, err := exchange(x)
		if !errors.Is(err, errExchangeLost) || len(c.calls) != 2 {
			t.Fatalf("%d sends, %v", len(c.calls), err)
		}
	})
	t.Run("no retry outside the window", func(t *testing.T) {
		c := &countingTripper{fn: func(int) (*http.Response, error) { time.Sleep(60 * time.Millisecond); return nil, errors.New("reset") }}
		_, err := exchange(&exchangeOnce{base: sending(c), pause: time.Millisecond, within: 50 * time.Millisecond})
		if !errors.Is(err, errExchangeLost) || len(c.calls) != 1 {
			t.Fatalf("%d sends, %v", len(c.calls), err)
		}
	})
	for name, first := range map[string]func() (*http.Response, error){
		"502":          func() (*http.Response, error) { return answer(502, "bad gateway") },
		"200 not JSON": func() (*http.Response, error) { return answer(200, `{"acc`) },
	} {
		t.Run(name, func(t *testing.T) {
			c := &countingTripper{fn: func(n int) (*http.Response, error) {
				if n == 1 {
					return first()
				}
				return answer(200, `{}`)
			}}
			resp, err := exchange(&exchangeOnce{base: sending(c), pause: time.Millisecond})
			if err != nil || resp.StatusCode != 200 || len(c.calls) != 2 {
				t.Fatalf("%d sends, %v", len(c.calls), err)
			}
			c = &countingTripper{fn: func(int) (*http.Response, error) { return first() }}
			if _, err := exchange(&exchangeOnce{base: sending(c), pause: time.Millisecond}); !errors.Is(err, errExchangeLost) {
				t.Fatalf("twice: %v", err)
			}
		})
	}
}

// N8: a spent token is not sent again, and a disk that cannot sync counts as one that cannot be written.
func TestTheStoreRefuses(t *testing.T) {
	r := newRig(t)
	r.healthy()
	s := newStore(r.st, 0, 0)
	if _, err := s.Load(); err != nil {
		t.Fatal(err)
	}
	s.spent = true
	if _, err := s.Load(); !errors.Is(err, errTokenNotSaved) {
		t.Fatalf("spent: %v", err)
	}
	s.spent = false
	old := syncFile
	defer func() { syncFile = old }()
	syncFile = func(*os.File) error { return errors.New("I/O error") }
	if _, err := s.Load(); !errors.Is(err, errNotWritable) {
		t.Fatalf("fsync: %v", err)
	}
}

// Windows: the decision whether the background sync runs.
func TestWindowsDaemonDecision(t *testing.T) {
	r := newRig(t)
	written := time.Now().Add(-time.Hour)
	before, after := written.Add(-time.Minute), written.Add(time.Minute)
	w := func(pid int, at time.Time) Proc { return Proc{PID: pid, Image: `C:\x\foxsyncw.exe`, Started: at} }
	record := func(s string) {
		file := r.st.DataPath("daemon.pid")
		_ = os.Remove(file)
		if s != "" {
			write(t, file, s)
			_ = os.Chtimes(file, written, written)
		}
	}
	for name, c := range map[string]struct {
		file  string
		procs []Proc
		want  platform.LockState
	}{
		"recorded process runs":             {"7\n", []Proc{w(7, before), w(8, after)}, platform.LockHeld},
		"nothing but this check":            {"", []Proc{w(99, after), {PID: 5, Image: "firefox.exe"}}, platform.LockFree},
		"recorded one gone, only an older":  {"7\n", []Proc{w(8, before)}, platform.LockFree},
		"recorded one gone, a newer one":    {"7\n", []Proc{w(8, after)}, platform.LockUnknown},
		"its number reused by a newer one":  {"7\n", []Proc{w(7, after)}, platform.LockUnknown},
		"no record, something runs":         {"", []Proc{w(8, before)}, platform.LockUnknown},
		"unreadable record, something runs": {"x", []Proc{w(8, before)}, platform.LockUnknown},
		"one that cannot be looked at":      {"7\n", []Proc{{PID: 8, Image: "foxsync.exe", Unsure: true}}, platform.LockUnknown},
	} {
		record(c.file)
		if got := windowsDaemon(r.st, func() ([]Proc, error) { return c.procs, nil }, 99); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if got := windowsDaemon(r.st, func() ([]Proc, error) { return nil, errors.New("denied") }, 99); got != platform.LockUnknown {
		t.Errorf("no list: %v", got)
	}
}

// A healthy Windows computer, where the lock says nothing, exits 0.
func TestHealthyWindowsComputer(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.GOOS = "windows"
	r.env.Autostart = func() (string, string) { return "task", "" }
	r.locks["daemon.lock"] = platform.LockUnknown
	write(t, r.st.DataPath("daemon.pid"), "7\n")
	r.env.Processes = func() ([]Proc, error) {
		return []Proc{{PID: 7, Image: `C:\x\foxsyncw.exe`, Started: time.Now().Add(-time.Hour)}}, nil
	}
	rep := r.run()
	r.want(rep, "install.background_sync", Pass)
	if rep.ExitCode != 0 {
		t.Fatalf("exit %d\n%s", rep.ExitCode, dump(rep))
	}
	r.env.Processes = func() ([]Proc, error) { return nil, nil }
	r.want(r.run(), "install.background_sync", Fail)
}
