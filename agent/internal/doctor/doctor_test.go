package doctor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/platform"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// A healthy computer: every check passes, the exit status is 0, and the same list comes out as JSON.
func TestHealthyComputerAllPass(t *testing.T) {
	r := newRig(t)
	r.healthy()
	rep := r.run()
	for _, x := range rep.Results {
		if x.Status != Pass {
			t.Errorf("%s is %s: %s", x.ID, x.Status, x.Message)
		}
	}
	if rep.ExitCode != 0 || rep.Status != Pass {
		t.Fatalf("exit %d\n%s", rep.ExitCode, dump(rep))
	}
	for _, id := range []string{"install.binary_path", "install.background_sync", "install.autostart", "install.too_old", "install.version",
		"server.enrolled", "server.reachable", "server.policy_signature", "server.login", "server.account", "server.keys", "server.clock", "server.paused", "server.update_signature",
		"profiles.linked", "profiles.folder_exists", "profiles.linked_everywhere", "sync.layer", "sync.last_success", "sync.recent_errors",
		"conflicts.decided_reopened", "conflicts.twins", "conflicts.open"} {
		if len(find(rep, id)) == 0 {
			t.Errorf("no result with id %s", id)
		}
	}
	if len(find(rep, "sync.layer")) != 2 {
		t.Errorf("a Firefox profile has two layers, got %d sync.layer results", len(find(rep, "sync.layer")))
	}
}

// No settings at all: the first check fails, the others say they could not be checked, nothing crashes, nothing PASSes
// that needs a server or an account.
func TestNotEnrolled(t *testing.T) {
	r := newRig(t)
	rep := r.run()
	r.want(rep, "server.enrolled", Fail)
	if rep.ExitCode != 2 {
		t.Fatalf("exit %d", rep.ExitCode)
	}
	for _, id := range []string{"server.reachable", "server.login", "server.account", "server.keys", "profiles.linked", "sync.layer", "conflicts.open", "install.version"} {
		x := r.one(rep, id)
		if x.Status != Warn || !x.Unchecked {
			t.Errorf("%s must be an unchecked warning, got %s unchecked=%v: %s", id, x.Status, x.Unchecked, x.Message)
		}
	}
	if len(r.reqs) != 0 {
		t.Errorf("a computer that is not set up must not call any server: %v", r.reqs)
	}
}

// The server does not answer: that is one failure, and every check that needs it says it could not be checked (never PASS).
func TestServerUnreachable(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.srv.Close()
	rep := r.run()
	r.want(rep, "server.reachable", Fail)
	for _, id := range []string{"server.policy_signature", "server.login", "server.account", "server.keys", "server.clock", "server.update_signature", "install.version", "sync.layer", "conflicts.decided_reopened", "conflicts.twins", "conflicts.open"} {
		for _, x := range find(rep, id) {
			if x.Status == Pass {
				t.Errorf("%s must not pass without the server: %s", id, x.Message)
			}
			if !x.Unchecked {
				t.Errorf("%s must say it could not be checked: %s", id, x.Message)
			}
		}
	}
	if rep.ExitCode != 2 {
		t.Fatalf("exit %d", rep.ExitCode)
	}
	// local checks still ran
	r.want(rep, "profiles.folder_exists", Pass)
}

// A server that hangs must not hang doctor.
func TestServerThatHangsIsBoundedByTheTimeout(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.CallTimeout = 300 * time.Millisecond
	r.srv.Config.Handler = hangHandler{}
	start := time.Now()
	rep := r.run()
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %v", d)
	}
	r.want(rep, "server.reachable", Fail)
}

// The owner's case: the profiles are in Firefox, Waterfox is installed and holds none of them.
func TestWaterfoxInstalledButHoldsNoSyncedProfile(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.browsers = map[string]bool{"firefox": true, "waterfox": true}
	rep := r.run()
	x := r.want(rep, "profiles.linked_everywhere", Warn)
	if x.Subject != "Work" || !strings.Contains(x.Message, "Waterfox") || x.Fix != "Run: foxsync variant create "+r.pid+" --family waterfox" {
		t.Fatalf("%+v", x)
	}
	if rep.ExitCode != 1 {
		t.Fatalf("a warning only is exit 1, got %d", rep.ExitCode)
	}
	// a Chromium browser alone does not count: this computer uses no Chromium profile with foxsync
	r.browsers = map[string]bool{"firefox": true, "chrome": true}
	r.want(r.run(), "profiles.linked_everywhere", Pass)
}

// A synced profile this computer has not linked at all is also missing from an installed browser of the family in use.
func TestSyncedProfileNotLinkedHereAtAll(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.profiles = append(r.profiles, map[string]any{"id": ulid(5), "name": "Shop", "key_id": r.keyID, "family": "gecko", "heads": map[string]any{}})
	rep := r.run()
	x := r.want(rep, "profiles.linked_everywhere", Warn)
	if x.Subject != "Shop" || !strings.Contains(x.Fix, ulid(5)) {
		t.Fatalf("%+v", x)
	}
}

// A conflict the owner resolved comes back as an open entry: a failure, found with the merge package's own identity.
func TestResolvedConflictCameBackIsAFailure(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	loser := json.RawMessage(`"https://loser.example/SECRET-LOSER"`)
	entry := snapshot.ConflictEntry{Kind: "pref", Key: "browser.startup.homepage", Kept: "local", Other: loser, At: 10}
	decided := entry
	decided.Resolved, decided.ResolvedAction = 20, "keep_current"
	decided.Kept = "remote" // Kept is not part of the identity: a decision matches the loser whichever way round it was recorded
	sid := r.publish("common", 1, []snapshot.ConflictEntry{entry}, []snapshot.ConflictEntry{decided})
	_ = r.st.SetBase(m.Key(), "common", sid)
	rep := r.run()
	x := r.want(rep, "conflicts.decided_reopened", Fail)
	if !strings.Contains(x.Message, "already resolved") || !strings.Contains(x.Fix, "conflicts resolve") {
		t.Fatalf("%+v", x)
	}
	if rep.ExitCode != 2 {
		t.Fatalf("exit %d", rep.ExitCode)
	}
	if strings.Contains(dump(rep), "SECRET-LOSER") {
		t.Fatal("a conflict's value must never be printed")
	}
}

// An open entry no decision covers is only a warning (it needs the owner), twice recorded entries are counted once.
func TestOpenAndTwinConflicts(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	a := snapshot.ConflictEntry{Kind: "pref", Key: "a.pref", Kept: "local", Other: json.RawMessage(`"x"`), At: 10}
	twin := a
	twin.Kept = "remote" // an old agent records the same loser again with Kept flipped
	sid := r.publish("common", 1, []snapshot.ConflictEntry{a, twin}, nil)
	_ = r.st.SetBase(m.Key(), "common", sid)
	rep := r.run()
	r.want(rep, "conflicts.twins", Warn)
	r.want(rep, "conflicts.open", Warn)
	r.want(rep, "conflicts.decided_reopened", Pass)
	if rep.ExitCode != 1 {
		t.Fatalf("exit %d", rep.ExitCode)
	}
}

// Two foxsync programs on PATH: a warning when they are the same version, a failure when they differ (the background
// sync may be running the old one).
func TestTwoInstallsOnPath(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.paths = []Binary{
		{Path: "/home/alice/.local/bin/foxsync", Real: "/home/alice/.local/bin/foxsync", Version: "0.11.0-test"},
		{Path: "/usr/local/bin/foxsync", Real: "/usr/local/bin/foxsync", Version: "0.10.9"},
	}
	rep := r.run()
	x := r.want(rep, "install.binary_path", Fail)
	if !strings.Contains(x.Message, "2 copies") || !strings.Contains(x.Message, "0.10.9") {
		t.Fatalf("%+v", x)
	}
	r.paths[1].Version = "0.11.0-test"
	r.want(r.run(), "install.binary_path", Warn)
}

// The background sync is not running although this computer is set up and not paused.
func TestBackgroundSyncNotRunning(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.locks["daemon.lock"] = platform.LockFree
	x := r.want(r.run(), "install.background_sync", Fail)
	if strings.Contains(strings.ToLower(x.Message+x.Fix), "daemon") {
		t.Fatalf("plain words, please: %+v", x)
	}
	if err := r.st.SetUserPaused(true); err != nil {
		t.Fatal(err)
	}
	r.want(r.run(), "install.background_sync", Pass) // paused on purpose
	// a system that cannot say: the last sync decides
	_ = r.st.SetUserPaused(false)
	r.locks["daemon.lock"] = platform.LockUnknown
	r.want(r.run(), "install.background_sync", Pass)
	_ = r.st.SetTime("sync", "device", time.Now().Add(-5*time.Hour).UnixMilli())
	r.want(r.run(), "install.background_sync", Warn)
}

// The server refuses uploads from this version: a note the background sync keeps (agent_too_old).
func TestTooOldNote(t *testing.T) {
	r := newRig(t)
	r.healthy()
	old := state.RunningVersion
	state.RunningVersion = r.env.Version
	defer func() { state.RunningVersion = old }()
	if err := r.st.SaveQuotaNote(&state.QuotaNote{Quota: "agent_too_old", AgentVersion: r.env.Version, Message: "x", At: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	rep := r.run()
	x := r.want(rep, "install.too_old", Fail)
	if x.Fix != "Run: foxsync update" || rep.ExitCode != 2 {
		t.Fatalf("%+v exit %d", x, rep.ExitCode)
	}
}

func TestVersionAgainstTheServersTarget(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.want(r.run(), "server.update_signature", Pass) // none published
	r.manifest = []byte(`{"version":"9.9.9","files":{"foxsync-linux-amd64":{"sha256":"` + strings.Repeat("a", 64) + `","size":10}}}`)
	rep := r.run()
	r.want(rep, "server.update_signature", Pass)
	x := r.want(rep, "install.version", Warn)
	if !strings.Contains(x.Message, "9.9.9") {
		t.Fatalf("%+v", x)
	}
	// a manifest that is not signed with the release key is a failure
	r.pub = append([]byte(nil), r.pub...)
	r.pub[0] ^= 0xff
	r.want(r.run(), "server.update_signature", Fail)
}

// Layers that are legitimately waiting are not failures; they say what they wait for.
func TestLayerStates(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	// behind: the server has two newer versions of the shared layer than this computer's base
	oldBase, _ := r.st.Base(m.Key(), "common")
	n1 := r.publish("common", 11, nil, nil)
	n2 := r.publish("common", 12, nil, nil)
	r.listing = []map[string]any{{"id": n2, "profile_id": r.pid, "layer": "common", "manifest_blob": strings.Repeat("a", 64)},
		{"id": n1, "profile_id": r.pid, "layer": "common", "manifest_blob": strings.Repeat("a", 64)},
		{"id": oldBase, "profile_id": r.pid, "layer": "common", "manifest_blob": strings.Repeat("a", 64)}}
	layer := func(rep *Report, what string) *Result {
		for _, x := range find(rep, "sync.layer") {
			if strings.Contains(x.Subject, what) {
				return x
			}
		}
		t.Fatalf("no sync.layer for %s\n%s", what, dump(rep))
		return nil
	}
	x := layer(r.run(), "shared")
	if x.Status != Pass || !strings.Contains(x.Message, "2 newer versions") || !strings.Contains(x.Message, "background sync applies") {
		t.Fatalf("behind, browser closed: %+v", x)
	}
	r.inUse[m.Path] = true
	x = layer(r.run(), "shared")
	if x.Status != Pass || !strings.Contains(x.Message, "Waiting for Firefox to close") {
		t.Fatalf("behind, browser open: %+v", x)
	}
	r.inUse[m.Path] = false
	r.locks["daemon.lock"] = platform.LockFree
	x = layer(r.run(), "shared")
	if x.Status != Warn {
		t.Fatalf("behind and nothing running to catch up: %+v", x)
	}
	r.locks["daemon.lock"] = platform.LockHeld

	// merge pending: a merge was uploaded and waits for the browser to close
	if err := r.st.SetFolded(m.Key(), "common", state.Folded{Base: oldBase, Snapshot: n2, BlobID: strings.Repeat("b", 64), Sealed: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	r.inUse[m.Path] = true
	x = layer(r.run(), "shared")
	if x.Status != Pass || !strings.Contains(x.Message, "already merged") {
		t.Fatalf("merge pending, browser open: %+v", x)
	}
	r.inUse[m.Path] = false
	old := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(filepath.Join(r.st.Env.DataDir, "folded", firstFile(t, filepath.Join(r.st.Env.DataDir, "folded"))), old, old); err != nil {
		t.Fatal(err)
	}
	x = layer(r.run(), "shared")
	if x.Status != Warn || !strings.Contains(x.Message, "still has not been written") {
		t.Fatalf("merge pending for hours with the browser closed: %+v", x)
	}
	r.st.DropFolded(m.Key(), "common")

	// ahead: nothing uploaded from this computer yet
	r.mu.Lock()
	delete(r.heads, "common")
	r.profiles[0]["heads"] = map[string]any{"firefox": r.heads["firefox"]}
	r.mu.Unlock()
	if err := os.Remove(filepath.Join(r.st.Env.DataDir, "bases.json")); err != nil {
		t.Fatal(err)
	}
	_ = r.st.SetBase(m.Key(), "firefox", r.heads["firefox"])
	x = layer(r.run(), "shared")
	if x.Status != Pass || !strings.Contains(x.Message, "Nothing has been uploaded") {
		t.Fatalf("not uploaded yet: %+v", x)
	}
	// the server lost the history this computer synced from
	_ = r.st.SetBase(m.Key(), "common", ulid(555))
	x = layer(r.run(), "shared")
	if x.Status != Warn {
		t.Fatalf("server without data for a layer this computer synced: %+v", x)
	}
}

func firstFile(t *testing.T, dir string) string {
	es, err := os.ReadDir(dir)
	if err != nil || len(es) == 0 {
		t.Fatalf("no file in %s: %v", dir, err)
	}
	return es[0].Name()
}

// One profile that cannot be read must not stop the others, and a missing folder is a result, not a crash.
func TestOneBrokenProfileDoesNotStopTheRest(t *testing.T) {
	r := newRig(t)
	good := r.healthy()
	gone := r.mapping("firefox", "gone.profile")
	if err := os.RemoveAll(gone.Path); err != nil {
		t.Fatal(err)
	}
	gone.LogicalID = ulid(77) // not on the server either
	gone.LogicalName = "Shop"
	r.computer(good, gone)
	rep := r.run()
	x := r.want(rep, "profiles.folder_exists", Fail)
	if x.Subject != "Shop (Firefox)" {
		t.Fatalf("%+v", x)
	}
	if n := len(find(rep, "sync.layer")); n != 2 {
		t.Fatalf("the good profile's two layers must still be checked, got %d\n%s", n, dump(rep))
	}
	// --profile limits the run to one profile
	rep = r.run(Options{Profile: "Work"})
	r.want(rep, "profiles.folder_exists", Pass)
}

// The key a profile needs is not on this computer.
func TestMissingKey(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.profiles[0]["key_id"] = ulid(31)
	rep := r.run()
	r.want(rep, "server.keys", Fail)
}

func TestAccountDisabledAndRevoked(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.srv.Config.Handler = statusHandler(403, `{"error":"account_disabled"}`)
	rep := r.run()
	r.want(rep, "server.account", Fail)
	r.srv.Config.Handler = statusHandler(401, `{"error":"invalid_refresh_token"}`)
	rep = r.run()
	r.want(rep, "server.login", Fail)
}

// The login check never waits for a busy refresh lock for long and never PASSes without having logged in.
func TestLoginSaysSoWhenTheRefreshLockIsBusy(t *testing.T) {
	r := newRig(t)
	r.healthy()
	f, err := os.OpenFile(filepath.Join(r.st.Env.DataDir, "refresh.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := platform.LockFile(f, false); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	rep := r.run()
	if time.Since(start) > 4*time.Second {
		t.Fatal("waited too long for the lock")
	}
	x := r.one(rep, "server.login")
	if x.Status != Warn || !x.Unchecked {
		t.Fatalf("%+v", x)
	}
	for _, q := range r.reqs {
		if q == "POST /api/token" {
			t.Fatal("must not spend the refresh token while another program holds the lock")
		}
	}
}

func TestPausedAndRecentErrors(t *testing.T) {
	r := newRig(t)
	r.healthy()
	if err := r.st.SetUserPaused(true); err != nil {
		t.Fatal(err)
	}
	r.want(r.run(), "server.paused", Warn)
	_ = r.st.SetUserPaused(false)
	_ = r.st.SetTime("sync", "device", time.Now().Add(-2*time.Hour).UnixMilli())
	now := time.Now().UTC().Format(time.RFC3339)
	old := time.Now().Add(-30 * time.Hour).UTC().Format(time.RFC3339)
	recovered := time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339) // before the last good sync: got over
	write(t, filepath.Join(r.st.Env.DataDir, "daemon.log"),
		"ts="+old+` level=warn msg="old problem"`+"\n"+
			"ts="+recovered+` level=warn msg="recovered problem"`+"\n"+
			"ts="+now+` level=warn msg="push failed" profile="X" err="SECRET-ERR"`+"\n"+
			"ts="+now+` level=warn msg="push failed" profile="X"`+"\n"+
			"ts="+now+" level=info msg=\"fine\"\n")
	rep := r.run()
	x := r.want(rep, "sync.recent_errors", Warn)
	if !strings.Contains(x.Message, "1 kind(s)") || !strings.Contains(x.Message, "push failed") || !strings.Contains(x.Message, "x2") || strings.Contains(x.Message+dump(rep), "SECRET-ERR") || strings.Contains(x.Message, "old problem") || strings.Contains(x.Message, "recovered problem") {
		t.Fatalf("%+v", x)
	}
}

// Windows computers are not told about daemons, cron or systemd.
func TestNoLinuxWordsInAnyMessage(t *testing.T) {
	r := newRig(t)
	r.env.GOOS = "windows"
	r.healthy()
	r.locks["daemon.lock"] = platform.LockFree
	r.env.Autostart = func() string { return "" }
	r.browsers = map[string]bool{"firefox": true, "waterfox": true}
	rep := r.run()
	for _, x := range rep.Results {
		low := strings.ToLower(x.Message + " " + x.Fix)
		for _, w := range []string{"daemon", "cron", "systemd", "systemctl", "crontab"} {
			if strings.Contains(low, w) {
				t.Errorf("%s says %q: %s / %s", x.ID, w, x.Message, x.Fix)
			}
		}
	}
}

// What leaves doctor holds no token, key, address or profile content, and the JSON has its documented shape.
func TestOutputHoldsNoSecretsAndHasTheDocumentedShape(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	loser := json.RawMessage(`{"title":"SECRET-BOOKMARK-TITLE","url":"https://secret.example/"}`)
	e := snapshot.ConflictEntry{Kind: "bookmark", Key: "guid1", Kept: "local", Other: loser, At: 10}
	sid := r.publish("common", 1, []snapshot.ConflictEntry{e}, nil)
	_ = r.st.SetBase(m.Key(), "common", sid)
	rep := r.run()
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b) + dump(rep)
	for _, secret := range []string{"fsr_", "fsa_", "AGE-SECRET-KEY", "SECRET-BOOKMARK-TITLE", "secret.example", "SECRET-PREF-VALUE", "fsrk1", "@"} {
		if strings.Contains(text, secret) {
			t.Errorf("the output contains %q", secret)
		}
	}
	var back map[string]any
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"schema_version", "agent_version", "os", "arch", "generated_at", "status", "exit_code", "summary", "results"} {
		if _, ok := back[k]; !ok {
			t.Errorf("JSON lacks %q", k)
		}
	}
	if back["schema_version"].(float64) != 1 || back["agent_version"] != "0.11.0-test" || back["os"] != "linux" {
		t.Fatalf("%v", back)
	}
	for _, res := range back["results"].([]any) {
		o := res.(map[string]any)
		for _, k := range []string{"id", "group", "status", "message"} {
			if o[k] == nil || o[k] == "" {
				t.Errorf("a result lacks %q: %v", k, o)
			}
		}
	}
}

// Check ids are part of the interface: this list only ever grows.
func TestCheckIDsAreStable(t *testing.T) {
	r := newRig(t)
	r.healthy()
	rep := r.run()
	have := map[string]bool{}
	for _, x := range rep.Results {
		have[x.ID] = true
	}
	for _, id := range strings.Fields(`install.binary_path install.background_sync install.tray install.autostart install.too_old install.version
		server.paused server.enrolled server.reachable server.policy_signature server.login server.account server.clock server.update_signature server.keys
		profiles.linked profiles.folder_exists profiles.linked_everywhere sync.layer sync.last_success sync.recent_errors
		conflicts.decided_reopened conflicts.twins conflicts.open`) {
		if !have[id] {
			t.Errorf("check %s is gone", id)
		}
	}
}
