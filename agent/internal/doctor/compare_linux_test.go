package doctor

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"foxsync/internal/state"
)

// These tests use profiles that were really synced with the rig's server, and put them into the states doctor tells
// apart. The verdict must come from those states: every case runs with a log that says the opposite.

const long = 3 * time.Hour

func (r *rig) prefs(m state.Mapping, home string) {
	write(r.t, filepath.Join(m.Path, "prefs.js"), "user_pref(\"browser.startup.homepage\", \""+home+"\");\n")
}

// browser opens or closes it, as doctor and as foxsync itself see that.
func (r *rig) browser(m state.Mapping, open bool) {
	r.t.Helper()
	r.inUse[m.Path] = open
	lock := filepath.Join(m.Path, "lock")
	_ = os.Remove(lock)
	if open {
		if err := os.Symlink(fmt.Sprintf("127.0.1.1:+%d", os.Getpid()), lock); err != nil {
			r.t.Fatal(err)
		}
	}
}

// serverMovesOn: another computer uploads a change, so this one is behind.
func (r *rig) serverMovesOn(m state.Mapping) {
	r.t.Helper()
	before, err := os.ReadFile(filepath.Join(m.Path, "prefs.js"))
	if err != nil {
		r.t.Fatal(err)
	}
	old := map[string]string{}
	for _, l := range []string{"common", m.Family} {
		old[l], _ = r.st.Base(m.Key(), l)
	}
	r.prefs(m, "https://other.example.org/")
	r.sync(m)
	write(r.t, filepath.Join(m.Path, "prefs.js"), string(before))
	for l, b := range old {
		if err := r.st.SetBase(m.Key(), l, b); err != nil {
			r.t.Fatal(err)
		}
	}
}

// aged makes every fact of the rig that old: files, the server's versions, the merge records, the last good round.
func (r *rig) aged(m state.Mapping, d time.Duration) {
	r.t.Helper()
	at := time.Now().Add(-d)
	for _, root := range []string{m.Path, filepath.Join(r.st.Env.DataDir, "folded")} {
		_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
			if err == nil && fi.Mode().IsRegular() {
				_ = os.Chtimes(p, at, at)
			}
			return nil
		})
	}
	r.mu.Lock()
	for _, sn := range r.snaps {
		sn["created_at"] = at.UnixMilli()
	}
	r.mu.Unlock()
	if err := r.st.SetTimes(at.UnixMilli(), "sync/device", "sync/"+m.Key()); err != nil {
		r.t.Fatal(err)
	}
}

// layers is the worst status of the sync.layer checks, and their messages.
func layers(rep *Report) (Status, string) {
	worst, msgs := Pass, ""
	for _, x := range find(rep, "sync.layer") {
		msgs += x.Message + "\n"
		if x.Status == Fail || x.Status == Warn && worst == Pass {
			worst = x.Status
		}
	}
	return worst, msgs
}

// exclusive holds the database the way a browser with an exclusive lock does (SQLite's shared bytes, write-locked).
func exclusive(t *testing.T, p string) (release func()) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	const ofdSetLk = 37 // F_OFD_SETLK: a lock that the same process can see
	fl := syscall.Flock_t{Type: syscall.F_WRLCK, Start: 0x40000002, Len: 510}
	if err := syscall.FcntlFlock(f.Fd(), ofdSetLk, &fl); err != nil {
		t.Fatal(err)
	}
	return func() { f.Close() }
}

func database(t *testing.T, p, value string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{"PRAGMA journal_mode=wal", "CREATE TABLE IF NOT EXISTS t(x)", "INSERT INTO t VALUES('" + value + "')"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func misleading(r *rig, failures bool) {
	at := time.Now().Add(-10 * time.Minute)
	if failures {
		r.log(logLineAt(at, "info", "daemon started"),
			logLineAt(at, "warn", "sync failed", "profile", r.pid),
			logLineAt(at, "warn", "push failed", "profile", r.pid),
			logLineAt(at, "warn", "skipped handlers.json: cannot be read (denied)", "profile", r.pid),
			logLineAt(at, "warn", "variant report failed", "err", "server returned 503"),
			logLineAt(at, "warn", "base report failed", "err", "server returned 429"),
			logLineAt(at, "warn", "key refresh failed"),
			logLineAt(at, "warn", "the account of this device is disabled"),
			logLineAt(at, "warn", "update check failed"))
		return
	}
	r.log(logLineAt(at, "info", "daemon started"), logLineAt(at, "info", "synced", "profile", r.pid, "status", "pushed"),
		logLineAt(at, "info", "applied remote changes", "profile", r.pid))
}

func TestVerdictFollowsTheRealState(t *testing.T) {
	change := func(r *rig, m state.Mapping) { r.prefs(m, "https://changed.example.org/") }
	cases := []struct {
		name    string
		set     func(r *rig, m state.Mapping)
		open    bool
		age     time.Duration
		want    Status
		message string
	}{
		{"in sync, closed", nil, false, time.Minute, Pass, "In sync"},
		{"in sync, closed, for long", nil, false, long, Pass, "In sync"},
		{"in sync, open", nil, true, time.Minute, Pass, "In sync"},
		{"in sync, open, for long", nil, true, long, Pass, "In sync"},
		{"local changes, closed", change, false, time.Minute, Pass, "waiting to go up"},
		{"local changes, closed, for long", change, false, long, Warn, "gone through for 3 hours"},
		{"local changes, open", change, true, time.Minute, Pass, "next push"},
		{"local changes, open, for long", change, true, long, Warn, "gone through for 3 hours"},
		{"server newer, closed", (*rig).serverMovesOn, false, time.Minute, Pass, "newer version"},
		{"server newer, closed, for long", (*rig).serverMovesOn, false, long, Warn, "newer version"},
		{"server newer, open", (*rig).serverMovesOn, true, time.Minute, Pass, "when Firefox closes"},
		{"server newer, open, for long", (*rig).serverMovesOn, true, long, Warn, "gone through for 3 hours"},
		{"unreadable, closed", unreadable, false, time.Minute, Warn, "cannot be read and were not checked"},
		{"unreadable, open, for long", unreadable, true, long, Warn, "cannot be read and were not checked"},
	}
	for _, c := range cases {
		for _, failures := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, log of failures %v", c.name, failures), func(t *testing.T) {
				r := newRig(t)
				m := r.healthy()
				if c.set != nil {
					c.set(r, m)
				}
				r.browser(m, c.open)
				r.aged(m, c.age)
				misleading(r, failures)
				rep := r.run()
				got, msgs := layers(rep)
				if got != c.want || !strings.Contains(msgs, c.message) {
					t.Fatalf("want %s with %q, got %s\n%s", c.want, c.message, got, dump(rep))
				}
				if c.want == Pass {
					for _, x := range rep.Results {
						if x.Group == GSync && x.Status != Pass {
							t.Fatalf("%s: %s", x.ID, x.Message)
						}
					}
				}
				if strings.HasPrefix(c.name, "unreadable") && strings.Contains(msgs, "In sync") && !strings.Contains(msgs, "not checked") {
					t.Fatalf("not checked read as in sync:\n%s", msgs)
				}
			})
		}
	}
}

func unreadable(r *rig, m state.Mapping) {
	r.t.Helper()
	p := filepath.Join(m.Path, "handlers.json")
	write(r.t, p, "{}")
	if err := os.Chmod(p, 0); err != nil {
		r.t.Fatal(err)
	}
	if _, err := os.ReadFile(p); err == nil {
		r.t.Skip("this user can read everything")
	}
}

// The browser was closed a moment ago and a file it had held, changed hours before, has not gone up yet.
func TestAJustClosedBrowserIsGivenTime(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	r.prefs(m, "https://changed.example.org/")
	r.aged(m, long)
	now := time.Now()
	_ = os.Chtimes(filepath.Join(m.Path, "prefs.js"), now, now)
	_ = r.st.SetTime("sync", m.Key(), now.UnixMilli())
	if got, _ := layers(r.run()); got != Pass {
		t.Fatal(got)
	}
}

// A file the open browser holds is not checked, and that is said; it never reads as "no changes".
func TestAHeldFileIsNotChecked(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	p := filepath.Join(m.Path, "content-prefs.sqlite")
	database(t, p, "a").Close()
	r.sync(m)
	database(t, p, "b").Close()
	r.browser(m, true)
	defer exclusive(t, p)()
	rep := r.run()
	got, msgs := layers(rep)
	if got != Pass || !strings.Contains(msgs, "that Firefox holds were not checked") {
		t.Fatalf("%s\n%s", got, dump(rep))
	}
}

// Finding A: a sync with the browser open uploads the merge and applies nothing.
func TestAMergeThatWasNotWrittenIsWaiting(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	r.serverMovesOn(m)
	write(t, filepath.Join(m.Path, "prefs.js"), "user_pref(\"browser.startup.page\", 3);\nuser_pref(\"browser.startup.homepage\", \"https://private.example/SECRET-PREF-VALUE\");\n")
	r.browser(m, true)
	r.sync(m)
	rep := r.run()
	if got, msgs := layers(rep); got != Pass || !strings.Contains(msgs, "merge that was uploaded is waiting") {
		t.Fatalf("browser open: %s\n%s", got, dump(rep))
	}
	r.browser(m, false)
	r.aged(m, long)
	rep = r.run()
	if got, msgs := layers(rep); got != Warn || !strings.Contains(msgs, "merge that was uploaded is waiting") {
		t.Fatalf("closed for long: %s\n%s", got, dump(rep))
	}
}

// A merge that had nothing to add leaves the server's version as it was; it is still to be written here.
func TestAMergeOnAnUnchangedHeadIsWaiting(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	base, _ := r.st.Base(m.Key(), "common")
	if err := r.st.SetFolded(m.Key(), "common", state.Folded{Base: base, Snapshot: base, BlobID: strings.Repeat("b", 64), Sealed: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	r.browser(m, true)
	rep := r.run()
	if got, msgs := layers(rep); got != Pass || !strings.Contains(msgs, "merge that was uploaded is waiting") {
		t.Fatalf("%s\n%s", got, dump(rep))
	}
}

// Finding B: a sync failed when the browser closed, the browser is open again and everything has gone through.
func TestAnOldFailureWithNothingWaitingPasses(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	r.browser(m, true)
	r.log(logLineAt(time.Now().Add(-time.Hour), "info", "browser exited; final sync", "profile", r.pid),
		logLineAt(time.Now().Add(-time.Hour), "warn", "sync failed", "profile", r.pid))
	rep := r.run()
	for _, x := range rep.Results {
		if x.Group == GSync && x.Status != Pass {
			t.Fatalf("%s: %s", x.ID, x.Message)
		}
	}
}

// Finding C: after a usage limit refused a file, a small upload of the same copy goes through while the browser holds
// that file.
func TestARefusedFileStillWaitingIsAFailure(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	p := filepath.Join(m.Path, "content-prefs.sqlite")
	database(t, p, "large").Close()
	now := time.Now()
	if err := r.st.SaveQuotaNote(&state.QuotaNote{Quota: "storage_bytes", Message: "Storage quota reached.", At: now.UnixMilli(), RetryAt: now.Add(15 * time.Minute).UnixMilli(), Copies: []string{m.Key()}}); err != nil {
		t.Fatal(err)
	}
	r.browser(m, true)
	release := exclusive(t, p)
	r.want(r.run(), "sync.quota", Fail) // held: not checked, so not over
	release()
	r.browser(m, false)
	r.want(r.run(), "sync.quota", Fail) // waiting
	r.sync(m)
	r.want(r.run(), "sync.quota", Pass) // nothing waits, whatever the note says
}

// Finding D: the unreadable file was repaired, and something other than the background sync uploaded it.
func TestARepairedFileIsFine(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	unreadable(r, m)
	r.sync(m)
	r.log(logLineAt(time.Now().Add(-time.Hour), "warn", "skipped handlers.json: cannot be read (denied)", "profile", r.pid))
	r.want(r.run(), "sync.skipped_files", Warn)
	if err := os.Chmod(filepath.Join(m.Path, "handlers.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.sync(m)
	rep := r.run()
	for _, x := range rep.Results {
		if x.Group == GSync && x.Status != Pass {
			t.Fatalf("%s: %s", x.ID, x.Message)
		}
	}
}

// What comparing a profile cannot see is over when doctor itself gets it from the server, and reported when it cannot.
func TestProblemsTheComparisonCannotSee(t *testing.T) {
	r := newRig(t)
	r.healthy()
	misleading(r, true)
	r.want(r.run(), "sync.recent_errors", Pass)
	r.intercept = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path != "/api/me" {
			return false
		}
		w.WriteHeader(503)
		return true
	}
	if x := r.want(r.run(), "sync.recent_errors", Warn); !strings.Contains(x.Message, "variant report failed") {
		t.Fatal(x.Message)
	}
}

// The comparison works on copies in a folder of its own, which is private, and gone again after a run, after a time
// limit and after an interrupt.
func TestTheTemporaryCopiesAreRemoved(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	r.prefs(m, "https://changed.example.org/")
	r.env.TempDir = t.TempDir()
	var progress strings.Builder
	r.env.Progress = &progress
	empty := func() {
		t.Helper()
		if es, err := os.ReadDir(r.env.TempDir); err != nil || len(es) != 0 {
			t.Fatalf("left behind: %v %v", es, err)
		}
	}
	staged := 0
	during := func(act func()) {
		r.intercept = func(w http.ResponseWriter, q *http.Request) bool {
			es, _ := os.ReadDir(r.env.TempDir)
			if len(es) == 0 || !strings.HasPrefix(q.URL.Path, "/api/snapshots/") {
				return false // no comparison is under way
			}
			staged++
			if fi, err := es[0].Info(); err != nil || fi.Mode().Perm() != 0o700 {
				t.Errorf("not private: %v", err)
			}
			act()
			return false
		}
	}
	during(func() {})
	r.run()
	empty()
	if staged == 0 {
		t.Fatal("the comparison was not seen at work")
	}
	if !strings.Contains(progress.String(), "Comparing Work (Firefox)") {
		t.Fatalf("no progress: %q", progress.String())
	}

	r.env.CompareTimeout = 500 * time.Millisecond
	during(func() { time.Sleep(time.Second) })
	rep := r.run()
	if got, msgs := layers(rep); got != Warn || !strings.Contains(msgs, "took more than") {
		t.Fatalf("%s\n%s", got, dump(rep))
	}
	empty()

	r.env.CompareTimeout = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	during(cancel)
	rep = Run(ctx, r.env, Options{})
	if got, _ := layers(rep); got == Pass {
		t.Fatalf("an interrupted comparison passed\n%s", dump(rep))
	}
	empty()
}

// The comparison reads live databases of the profile and changes nothing: not a byte of the profile, of the data folder
// (no staging, no cached download, no generation noted) or of the server.
func TestTheComparisonChangesNothing(t *testing.T) {
	for _, open := range []bool{false, true} {
		t.Run(fmt.Sprint("browser open ", open), func(t *testing.T) {
			r := newRig(t)
			m := r.healthy()
			held := database(t, filepath.Join(m.Path, "content-prefs.sqlite"), "a") // open: -wal and -shm beside it
			defer held.Close()
			crashed := filepath.Join(m.Path, "favicons.sqlite") // a -wal without -shm, as a crash leaves it
			other := database(t, crashed, "a")
			for _, s := range []string{"", "-wal"} {
				b, err := os.ReadFile(crashed + s)
				if err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(r.dir, "kept"+s), string(b))
			}
			other.Close()
			for _, s := range []string{"", "-wal"} {
				if err := os.Rename(filepath.Join(r.dir, "kept"+s), crashed+s); err != nil {
					t.Fatal(err)
				}
			}
			r.prefs(m, "https://changed.example.org/")
			if err := os.RemoveAll(r.st.BlobCacheDir()); err != nil {
				t.Fatal(err)
			}
			r.browser(m, open)
			r.env.TempDir = t.TempDir()
			before := tree(t, r.dir)
			rep := r.run()
			if _, msgs := layers(rep); !strings.Contains(msgs, "waiting to go up") {
				t.Fatalf("nothing was compared\n%s", dump(rep))
			}
			sameTree(t, before, tree(t, r.dir), "/data")
			if w := r.writes(); len(w) != 0 {
				t.Fatalf("writing requests: %v", w)
			}
		})
	}
}
