package doctor

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/paths"
	"foxsync/internal/platform"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// layerOf is the sync.layer result of one profile and layer.
func (r *rig) layerOf(rep *Report, profile, what string) *Result {
	r.t.Helper()
	for _, x := range find(rep, "sync.layer") {
		if strings.HasPrefix(x.Subject, profile) && strings.Contains(x.Subject, what) {
			return x
		}
	}
	r.t.Fatalf("no sync.layer for %s %s\n%s", profile, what, dump(rep))
	return nil
}

// behind publishes one newer shared layer, made at the given time.
func (r *rig) behind(m state.Mapping, at time.Time) {
	r.t.Helper()
	old, _ := r.st.Base(m.Key(), "common")
	n := r.publish("common", 50, nil, nil)
	r.list(at, n, old)
}

// secondProfile links a second synced profile "Shop" that is in sync.
func (r *rig) secondProfile(first state.Mapping) state.Mapping {
	r.t.Helper()
	m := r.mapping("firefox", "def.shop")
	m.LogicalID, m.LogicalName = ulid(5), "Shop"
	r.computer(first, m)
	r.profiles = append(r.profiles, map[string]any{"id": ulid(5), "name": "Shop", "key_id": r.keyID, "family": "gecko", "heads": map[string]any{}})
	return m
}

// Finding 1: one profile that syncs must not hide another that never does.
func TestAWorkingProfileDoesNotHideAFailingOne(t *testing.T) {
	r := newRig(t)
	work := r.healthy()
	shop := r.secondProfile(work)
	r.behind(work, time.Now().Add(-21*24*time.Hour))
	var lines []string
	for i := 40; i > 0; i-- {
		at := time.Now().Add(-time.Duration(i) * 30 * time.Minute)
		lines = append(lines, logLineAt(at, "warn", "sync failed", "profile", work.LogicalID, "family", "firefox"),
			logLineAt(at.Add(time.Minute), "info", "synced", "profile", shop.LogicalID, "family", "firefox"))
	}
	r.log(lines...)
	rep := r.run()
	x := r.want(rep, "sync.recent_errors", Warn)
	if !strings.Contains(x.Message, "Work (Firefox)") || strings.Contains(x.Message, "Shop") {
		t.Fatalf("%+v", x)
	}
	if l := r.layerOf(rep, "Work", "shared"); l.Status != Warn {
		t.Fatalf("%+v", l)
	}
	if rep.ExitCode == 0 {
		t.Fatal("not everything is fine")
	}
}

func TestBehindHasAnAgeLimit(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	r.behind(m, time.Now().Add(-10*time.Minute))
	if l := r.layerOf(r.run(), "Work", "shared"); l.Status != Pass {
		t.Fatalf("behind for minutes: %+v", l)
	}
	r.list(time.Now().Add(-3*time.Hour), r.heads["common"], mustBase(t, r, m, "common"))
	if l := r.layerOf(r.run(), "Work", "shared"); l.Status != Warn || !strings.Contains(l.Message, "behind for 3 hours") {
		t.Fatalf("behind for hours with the browser closed: %+v", l)
	}
	r.inUse[m.Path] = true
	if l := r.layerOf(r.run(), "Work", "shared"); l.Status != Pass {
		t.Fatalf("an open browser legitimately waits: %+v", l)
	}
}

func mustBase(t *testing.T, r *rig, m state.Mapping, layer string) string {
	t.Helper()
	b, err := r.st.Base(m.Key(), layer)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A failure is history only after a later success of the same profile in the same browser.
func TestWhatGetsAProfileOverAFailure(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	wf := r.mapping("waterfox", "ghi.work")
	r.computer(m, wf)
	for _, l := range []string{"common", "waterfox"} {
		_ = r.st.SetBase(wf.Key(), l, r.publish(l, 60+len(l), nil, nil))
	}
	_ = r.st.SetBase(m.Key(), "common", r.heads["common"])
	at := time.Now().Add(-time.Hour)
	fail := logLineAt(at, "warn", "sync failed", "profile", r.pid, "family", "waterfox")
	// the other browser's success proves nothing about this one, and neither does a line that names no browser
	r.log(fail, logLineAt(at.Add(time.Minute), "info", "synced", "profile", r.pid, "family", "firefox"),
		logLineAt(at.Add(2*time.Minute), "info", "synced", "profile", r.pid))
	r.want(r.run(), "sync.recent_errors", Warn)
	r.log(fail, logLineAt(at.Add(time.Minute), "info", "syncing again after a problem", "profile", r.pid, "family", "waterfox", "round", "sync"))
	r.want(r.run(), "sync.recent_errors", Pass)
}

// Uploads that fail while the base equals the head: "newest version" alone would be a false PASS.
func TestFailingUploadsShowOnTheLayer(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	r.log(logLineAt(time.Now().Add(-time.Minute), "warn", "push failed", "profile", m.LogicalID, "family", "firefox"))
	rep := r.run()
	if l := r.layerOf(rep, "Work", "shared"); l.Status != Warn || !strings.Contains(l.Message, "failed") {
		t.Fatalf("%+v", l)
	}
}

// The whole log is read: a busy profile must not push another one's errors out of sight.
func TestManyLogLinesDoNotHideAnError(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	lines := []string{logLineAt(time.Now().Add(-time.Hour), "warn", "push failed", "profile", m.LogicalID, "family", "firefox")}
	for i := 0; i < 1000; i++ {
		lines = append(lines, logLineAt(time.Now().Add(-time.Minute), "info", "browser running", "profile", ulid(5)))
	}
	r.log(lines...)
	r.want(r.run(), "sync.recent_errors", Warn)
}

// Finding 4: every head is read, however many there are.
func TestConflictsInTheLastOfManyProfiles(t *testing.T) {
	r := newRig(t)
	r.healthy()
	var maps []state.Mapping
	last := 40
	for i := 1; i <= last; i++ {
		id := fmt.Sprintf("01N%023d", i)
		m := r.mapping("firefox", fmt.Sprintf("p%02d", i))
		m.LogicalID, m.LogicalName = id, fmt.Sprintf("P%02d", i)
		maps = append(maps, m)
		var open []snapshot.ConflictEntry
		if i == last {
			open = []snapshot.ConflictEntry{{Kind: "pref", Key: "a.pref", Kept: "local", Other: json.RawMessage(`"x"`), At: 10}}
		}
		sid := r.publishFor(id, "common", 1000+i, open)
		r.profiles = append(r.profiles, map[string]any{"id": id, "name": m.LogicalName, "key_id": r.keyID, "family": "gecko", "heads": map[string]any{"common": sid}})
	}
	r.computer(maps...)
	x := r.want(r.run(), "conflicts.open", Warn)
	if !strings.HasPrefix(x.Subject, "P40") {
		t.Fatalf("%+v", x)
	}
}

// A linked profile the server does not list was not looked at.
func TestConflictsOfAMissingProfileAreNotAPass(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	gone := r.mapping("firefox", "gone")
	gone.LogicalID = ulid(77)
	r.computer(m, gone)
	rep := r.run()
	for _, id := range []string{"conflicts.decided_reopened", "conflicts.twins", "conflicts.open"} {
		if x := r.one(rep, id); x.Status == Pass {
			t.Errorf("%+v", x)
		}
	}
}

// Finding 5: a usage limit and files that were left out.
func TestQuotaAndSkippedFiles(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	r.want(r.run(), "sync.quota", Pass)
	r.want(r.run(), "sync.skipped_files", Pass)
	for _, q := range []string{"storage_bytes", "commits_per_day", "snapshot_rows"} {
		if err := r.st.SaveQuotaNote(&state.QuotaNote{Quota: q, Message: "Limit reached.", RetryAt: time.Now().Add(time.Minute).UnixMilli(), At: time.Now().UnixMilli()}); err != nil {
			t.Fatal(err)
		}
		rep := r.run()
		r.want(rep, "sync.quota", Fail)
		if rep.ExitCode != 2 {
			t.Fatalf("exit %d", rep.ExitCode)
		}
	}
	_ = r.st.SaveQuotaNote(nil)
	if _, err := r.st.SetSkipped(m.Key(), "firefox", []string{"skipped prefs.js: cannot be read"}); err != nil {
		t.Fatal(err)
	}
	r.want(r.run(), "sync.skipped_files", Warn)
}

// Finding 6: the program the background sync runs.
func TestTheBackgroundSyncRunsAnotherProgram(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.want(r.run(), "install.running_program", Pass)
	r.env.LockHolder = func(string) (string, bool) { return "/opt/old/foxsync", true }
	r.env.VersionOf = func(string) string { return "0.9.0" }
	x := r.want(r.run(), "install.running_program", Fail)
	if !strings.Contains(x.Message, "0.9.0") {
		t.Fatalf("%+v", x)
	}
	r.env.VersionOf = func(string) string { return r.env.Version }
	r.want(r.run(), "install.running_program", Warn)
	r.env.VersionOf = func(string) string { return "" }
	r.want(r.run(), "install.running_program", Warn)
	r.env.LockHolder = func(string) (string, bool) { return "/usr/bin/foxsync (deleted)", true }
	r.want(r.run(), "install.running_program", Warn)
	r.env.LockHolder = func(string) (string, bool) { return "", false }
	if x := r.want(r.run(), "install.running_program", Warn); !x.Unchecked {
		t.Fatalf("%+v", x)
	}
}

// The refusal as too old is read whatever version wrote it.
func TestTooOldNoteOfAnotherVersion(t *testing.T) {
	r := newRig(t)
	r.healthy()
	old := state.RunningVersion
	state.RunningVersion = r.env.Version
	defer func() { state.RunningVersion = old }()
	if err := r.st.SaveQuotaNote(&state.QuotaNote{Quota: "agent_too_old", AgentVersion: "0.9.0", At: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	r.want(r.run(), "install.too_old", Pass) // another version runs now: the refusal is history
	r.env.LockHolder = func(string) (string, bool) { return "/opt/old/foxsync", true }
	r.env.VersionOf = func(string) string { return "0.9.0" }
	r.want(r.run(), "install.too_old", Fail)
}

// Finding 7: "cannot tell" never turns "behind" into a pass.
func TestBehindWithAnUnknownBackgroundSync(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	r.behind(m, time.Now().Add(-time.Minute))
	r.locks["daemon.lock"] = platform.LockUnknown
	if l := r.layerOf(r.run(), "Work", "shared"); l.Status != Warn {
		t.Fatalf("%+v", l)
	}
}

// Finding 8: an entry that is there and switched off.
func TestAutostartSwitchedOff(t *testing.T) {
	dir := t.TempDir()
	env := paths.Env{XDGConfig: dir, DataDir: filepath.Join(dir, "data")}
	desktop := filepath.Join(dir, "autostart", "foxsync.desktop")
	unit := filepath.Join(dir, "systemd", "user", "foxsync.service")
	wants := filepath.Join(dir, "systemd", "user", "default.target.wants", "foxsync.service")
	t.Setenv("FOXSYNC_HOME", dir) // no look at the real crontab
	check := func(wantOn string, wantOff bool) {
		t.Helper()
		on, off := autostartState(env, "linux", nil)
		if on != wantOn || (off != "") != wantOff {
			t.Fatalf("on=%q off=%q, want %q %v", on, off, wantOn, wantOff)
		}
	}
	check("", false)
	for _, entry := range []string{"Hidden=true", "X-GNOME-Autostart-enabled=false"} {
		write(t, desktop, "[Desktop Entry]\nExec=foxsync daemon\n"+entry+"\n")
		check("", true)
	}
	write(t, desktop, "[Desktop Entry]\nExec=foxsync daemon\nX-GNOME-Autostart-enabled=true\n")
	check("autostart", false)
	if err := os.Remove(desktop); err != nil {
		t.Fatal(err)
	}
	write(t, unit, "[Service]\n")
	check("", true)
	write(t, wants, "[Service]\n")
	check("systemd", false)

	// Windows: the marker alone says nothing about the task
	t.Setenv("FOXSYNC_HOME", "")
	write(t, filepath.Join(env.DataDir, "task.xml"), "<Task/>")
	on, off := autostartState(env, "windows", func() (string, error) { return "<Settings><Enabled>false</Enabled></Settings>", nil })
	if on != "" || off == "" {
		t.Fatalf("disabled task: %q %q", on, off)
	}
	on, off = autostartState(env, "windows", func() (string, error) { return "", os.ErrNotExist })
	if on != "" || off == "" {
		t.Fatalf("no task: %q %q", on, off)
	}
	if on, _ = autostartState(env, "windows", func() (string, error) { return "<Task/>", nil }); on != "task" {
		t.Fatalf("enabled task: %q", on)
	}
}

func TestAutostartResults(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.Autostart = func() (string, string) { return "", "the startup entry is switched off" }
	x := r.want(r.run(), "install.autostart", Warn)
	if !strings.Contains(x.Message, "switched off") {
		t.Fatalf("%+v", x)
	}
	r.env.Autostart = func() (string, string) { return "", "" }
	r.want(r.run(), "install.autostart", Warn)
	r.env.OptedOut = func() bool { return true } // removed on purpose
	r.want(r.run(), "install.autostart", Pass)
}

// Finding 9 and its siblings: damaged local state.
func TestDamagedLocalState(t *testing.T) {
	for name, c := range map[string]struct {
		file, content, id string
	}{
		"bases cut short":     {"bases.json", `{"01M`, "sync.layer"},
		"bases, state files":  {"bases.json", `{"01M`, "sync.state_files"},
		"times":               {"times.json", `nope`, "sync.state_files"},
		"skipped":             {"skipped.json", `[`, "sync.skipped_files"},
		"guard":               {"guard.json", `[`, "sync.state_files"},
		"sync settings":       {"sync-settings.json", `{`, "sync.state_files"},
		"quota note":          {"quota-note.json", `{`, "sync.quota"},
		"empty login token":   {"refresh_token", "", "server.enrolled"},
		"damaged login token": {"refresh_token", "rubbish\n", "server.enrolled"},
		"damaged device key":  {"device.key", "rubbish\n", "server.enrolled"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.healthy()
			write(t, filepath.Join(r.st.Env.DataDir, c.file), c.content)
			rep := r.run()
			got := find(rep, c.id)
			if len(got) == 0 || got[0].Status == Pass {
				t.Fatalf("%s must not pass\n%s", c.id, dump(rep))
			}
			if (c.id == "sync.layer" || c.id == "server.enrolled" || c.id == "sync.state_files") && got[0].Status != Fail {
				t.Fatalf("%s: want FAIL, got %+v", c.id, got[0])
			}
		})
	}
}

func TestUnreadableSettingsFileIsNotAFreshComputer(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.locks["daemon.lock"] = platform.LockFree
	write(t, filepath.Join(r.st.Env.ConfigDir, "config.json"), "{")
	rep := r.run()
	for _, id := range []string{"install.background_sync", "install.autostart", "sync.layer", "conflicts.open", "profiles.linked"} {
		for _, x := range find(rep, id) {
			if x.Status == Pass {
				t.Errorf("%s passes: %s", id, x.Message)
			}
		}
	}
	r.want(rep, "server.enrolled", Fail)
}

func TestProfileFilterThatMatchesNothing(t *testing.T) {
	r := newRig(t)
	r.healthy()
	rep := r.run(Options{Profile: "Nope"})
	for _, x := range rep.Results {
		if x.Status == Pass && (x.Group == GSync || x.Group == GConflicts || x.Group == GProfiles && x.ID != "profiles.linked") {
			t.Errorf("%s passes without a profile: %s", x.ID, x.Message)
		}
	}
}

func TestNoLogAndUnreadableLog(t *testing.T) {
	r := newRig(t)
	r.healthy()
	p := filepath.Join(r.st.Env.DataDir, "daemon.log")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if x := r.want(r.run(), "sync.recent_errors", Warn); !x.Unchecked {
		t.Fatalf("%+v", x)
	}
	if err := os.Mkdir(p, 0o700); err != nil { // there, and not readable as a file
		t.Fatal(err)
	}
	if x := r.want(r.run(), "sync.recent_errors", Warn); !x.Unchecked {
		t.Fatalf("%+v", x)
	}
}

func TestSyncHeldByTheOtherBrowser(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	if err := r.st.SetGuard(m.Path, state.GuardEntry{Path: m.Path, Expected: "firefox", Seen: "waterfox"}, true); err != nil {
		t.Fatal(err)
	}
	rep := r.run()
	r.want(rep, "sync.held", Warn)
	if l := r.layerOf(rep, "Work", "shared"); l.Status != Warn {
		t.Fatalf("%+v", l)
	}
}

func TestTwoInstallsOfUnknownVersion(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.paths = []Binary{{Path: "/a/foxsync", Real: "/a/foxsync", Version: "0.11.0-test"}, {Path: "/b/foxsync", Real: "/b/foxsync"}}
	r.want(r.run(), "install.binary_path", Warn) // not known to differ
}

func TestAFileThatCannotRunIsNotACopy(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "foxsync"), "not a program") // mode 0600
	t.Setenv("PATH", dir)
	if got := findOnPath("linux"); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// Finding 10: no answer is not a bad update, and only a missing manifest means none is published.
func TestUpdateAnswers(t *testing.T) {
	manifest := `{"version":"9.9.9","files":{"foxsync-linux-amd64":{"sha256":"` + strings.Repeat("a", 64) + `","size":10}}}`
	for name, c := range map[string]struct {
		path      string
		status    int
		want      Status
		unchecked bool
	}{
		"manifest 503":           {"/agent/manifest.json", 503, Warn, true},
		"signature 503":          {"/agent/manifest.json.sig", 503, Warn, true},
		"manifest 403":           {"/agent/manifest.json", 403, Warn, true},
		"signature missing":      {"/agent/manifest.json.sig", 404, Fail, false},
		"manifest missing":       {"/agent/manifest.json", 404, Pass, false},
		"connection cut":         {"/agent/manifest.json", -1, Warn, true},
		"body cut":               {"/agent/manifest.json", -2, Warn, true},
		"signature body cut":     {"/agent/manifest.json.sig", -2, Warn, true},
		"everything is in order": {"", 0, Pass, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.healthy()
			r.manifest = []byte(manifest)
			r.intercept = func(w http.ResponseWriter, q *http.Request) bool {
				if q.URL.Path != c.path {
					return false
				}
				switch c.status {
				case -1:
					cut(w, "")
				case -2:
					cut(w, "HTTP/1.1 200 OK\r\ncontent-length: 500\r\n\r\n{\"ver")
				default:
					w.WriteHeader(c.status)
				}
				return true
			}
			x := r.want(r.run(), "server.update_signature", c.want)
			if x.Unchecked != c.unchecked {
				t.Fatalf("%+v", x)
			}
		})
	}
}

// cut writes what it is given as the raw answer and closes the connection.
func cut(w http.ResponseWriter, raw string) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		panic(err)
	}
	_, _ = conn.Write([]byte(raw))
	_ = conn.Close()
}

// Finding 11.
func TestSignedPolicyOlderThanTheBuiltInOne(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.EmbeddedPolicyVersion = func() int { return policy.Embedded().Version + 1 }
	x := r.want(r.run(), "server.policy_signature", Pass)
	if !strings.Contains(x.Message, "built-in rules are used") {
		t.Fatalf("%+v", x)
	}
	r.pub = ed25519.NewKeyFromSeed(make([]byte, 32)).Public().(ed25519.PublicKey) // and a bad signature still fails
	r.want(r.run(), "server.policy_signature", Fail)
}

// Finding 12: the hint starts something.
func TestHintWhenTheBackgroundSyncIsStopped(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.locks["daemon.lock"] = platform.LockFree
	if x := r.want(r.run(), "install.background_sync", Fail); !strings.Contains(x.Fix, "foxsync install-service") || strings.Contains(x.Fix, "resume") {
		t.Fatalf("%+v", x)
	}
	r.env.Autostart = func() (string, string) { return "autostart", "" }
	if x := r.want(r.run(), "install.background_sync", Fail); !strings.Contains(x.Fix, "foxsync ui") {
		t.Fatalf("%+v", x)
	}
}

// Finding 13: a new computer whose first transfer waits for the open browser is fine.
func TestFirstTransferWaitingForTheBrowser(t *testing.T) {
	r := newRig(t)
	m := r.mapping("firefox", "abc.work")
	m.FirstTransfer = state.TransferAdopt
	r.computer(m)
	r.publish("common", 1, nil, nil)
	r.publish("firefox", 2, nil, nil)
	r.list(time.Now().Add(-48*time.Hour), r.heads["common"])
	_ = r.st.SetTime("sync", "device", 0)
	r.inUse[m.Path] = true
	r.log(logLineAt(time.Now().Add(-time.Minute), "warn", "profile was never synced and waits for the browser to close to join the synced profile", "profile", r.pid))
	rep := r.run()
	r.want(rep, "sync.first_transfer", Pass)
	r.want(rep, "sync.last_success", Pass)
	r.want(rep, "sync.recent_errors", Pass)
	if rep.ExitCode != 0 {
		t.Fatalf("exit %d\n%s", rep.ExitCode, dump(rep))
	}
	// browser closed: due now; with nothing running it is a warning
	r.inUse[m.Path] = false
	_ = r.st.SetTime("sync", "device", time.Now().UnixMilli())
	r.want(r.run(), "sync.first_transfer", Pass)
	r.locks["daemon.lock"] = platform.LockFree
	r.want(r.run(), "sync.first_transfer", Warn)
}

// Finding 13: a computer that was off or asleep gets a moment after it started or woke.
func TestGraceAfterBootOrSleep(t *testing.T) {
	ago := func(d time.Duration) time.Time { return time.Now().Add(-d) }
	four := 4 * 24 * time.Hour
	r := newRig(t)
	m := r.healthy()
	_ = r.st.SetTime("sync", "device", ago(four).UnixMilli())
	r.behind(m, ago(three))
	r.log(logLineAt(ago(four), "info", "synced", "profile", r.pid, "family", "firefox"))
	r.want(r.run(), "sync.last_success", Fail)

	r.env.BootTime = func() time.Time { return ago(2 * time.Minute) }
	rep := r.run()
	r.want(rep, "sync.last_success", Pass)
	if l := r.layerOf(rep, "Work", "shared"); l.Status != Pass {
		t.Fatalf("it could not apply while it was off: %+v", l)
	}
	r.env.BootTime = func() time.Time { return ago(time.Hour) }
	r.want(r.run(), "sync.last_success", Fail) // the grace is over

	r.env.BootTime = func() time.Time { return time.Time{} }
	r.log(logLineAt(ago(four), "info", "synced"), logLineAt(ago(time.Minute), "info", "resumed after a pause", "after", "96h0m0s"))
	r.want(r.run(), "sync.last_success", Pass)
	r.log(logLineAt(ago(four), "info", "synced"), logLineAt(ago(time.Minute), "info", "daemon started"))
	r.want(r.run(), "sync.last_success", Pass)
	// a program that keeps starting again leaves no silence: no grace
	r.log(logLineAt(ago(2*time.Minute), "info", "daemon started"), logLineAt(ago(time.Minute), "info", "daemon started"))
	r.want(r.run(), "sync.last_success", Fail)
	// trouble since it woke: no grace
	r.log(logLineAt(ago(four), "info", "synced"), logLineAt(ago(2*time.Minute), "info", "resumed after a pause"),
		logLineAt(ago(time.Minute), "warn", "cannot open engine"))
	r.want(r.run(), "sync.last_success", Fail)
}

const three = 3 * 24 * time.Hour

// Finding 18: the thresholds.
func TestLastSuccessThresholds(t *testing.T) {
	r := newRig(t)
	r.healthy()
	for age, want := range map[time.Duration]Status{time.Hour: Pass, 30 * time.Hour: Warn, 80 * time.Hour: Fail, -time.Hour: Warn} {
		_ = r.st.SetTime("sync", "device", time.Now().Add(-age).UnixMilli())
		r.want(r.run(), "sync.last_success", want)
	}
}

func TestClockThresholds(t *testing.T) {
	for skew, want := range map[time.Duration]Status{0: Pass, 5 * time.Minute: Warn, -5 * time.Minute: Warn, time.Hour: Fail, -time.Hour: Fail} {
		r := newRig(t)
		r.healthy()
		r.dateSkew = skew
		r.want(r.run(), "server.clock", want)
	}
}

func TestAccountPauseAndBookmarksPending(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	if err := r.st.SaveSyncSettings(state.SyncSettingsCache{Paused: true}); err != nil {
		t.Fatal(err)
	}
	x := r.want(r.run(), "server.paused", Warn)
	if !strings.Contains(x.Message, "whole account") {
		t.Fatalf("%+v", x)
	}
	_ = r.st.SaveSyncSettings(state.SyncSettingsCache{})
	m.BookmarksPending = true
	r.computer(m)
	r.want(r.run(), "sync.bookmarks_pending", Warn)
}

// Finding 14: an installed flatpak browser is found by its folder.
func TestFlatpakBrowserIsFoundWithoutRunningFlatpak(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.realBrowserLookup()
	if err := os.MkdirAll(filepath.Join(r.home, ".local", "share", "flatpak", "app", "net.waterfox.waterfox"), 0o700); err != nil {
		t.Fatal(err)
	}
	before := tree(t, r.dir)
	r.want(r.run(), "profiles.linked_everywhere", Warn)
	sameTree(t, before, tree(t, r.dir), "/data")
}

// A crash in one group leaves the others.
func TestACrashInOneGroupDoesNotStopTheRest(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.Installed = func() map[string]bool { panic("boom") }
	rep := r.run()
	r.want(rep, "doctor.internal", Fail)
	r.one(rep, "conflicts.open")
}

// A manifest that verifies and cannot be compared with this program's version is not a bad signature.
func TestAVerifiedManifestIsNotABadSignature(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.Version = "not-a-version"
	r.manifest = []byte(`{"version":"9.9.9","files":{"foxsync-linux-amd64":{"sha256":"` + strings.Repeat("a", 64) + `","size":10}}}`)
	rep := r.run()
	r.want(rep, "server.update_signature", Pass)
	if x := r.one(rep, "install.version"); x.Status == Pass {
		t.Fatalf("%+v", x)
	}
}
