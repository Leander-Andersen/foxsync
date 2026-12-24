package engine

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/state"
)

// onRequest runs do once, at the first request whose method and path match.
func (r *stickRig) onRequest(method, part string, do func()) {
	done := false
	r.ms.setFail(func(_ http.ResponseWriter, q *http.Request) bool {
		if !done && q.Method == method && strings.Contains(q.URL.Path, part) {
			done = true
			do()
		}
		return false
	})
}

// The browser saves something after the push has read the profile and before the apply writes to it: the apply must not
// write over it, neither when it only takes the other computer's version nor when it merges (DESIGN section 75).
func TestApplyLeavesWhatWasWrittenAfterReading(t *testing.T) {
	for _, merge := range []bool{false, true} {
		r := newStickRig(t)
		syncBoth(t, r)
		joined(t, r)
		setK(t, r.ma, "from A", time.Minute)
		if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil || out.Conflict != nil {
			t.Fatal(out.Err, out.Conflict)
		}
		if merge {
			writePrefs(t, r.mb, `"k", "orig"`, `"shared.pref", "1"`, `"b.pref", "1"`)
		}
		wrote := false
		r.onRequest("GET", "/blobs/", func() { // the push has read the profile; the other computer's version is on its way
			wrote = true
			writePrefs(t, r.mb, `"k", "orig"`, `"shared.pref", "just closed"`)
		})
		out := r.b.SyncProfile(r.ctx, r.mb)
		r.ms.setFail(nil)
		if out.Err != nil || out.Conflict != nil || !wrote {
			t.Fatalf("merge %v: %v %v, written meanwhile %v", merge, out.Err, out.Conflict, wrote)
		}
		if p := prefsText(t, r.mb); !strings.Contains(p, "just closed") || !strings.Contains(p, "from A") {
			t.Fatalf("merge %v: B's last change or A's change is gone:\n%s", merge, p)
		}
		syncBoth(t, r)
		if p := prefsText(t, r.ma); !strings.Contains(p, "just closed") {
			t.Fatalf("merge %v: B's last change never reached A:\n%s", merge, p)
		}
	}
}

// The browser holds a database locked while the push reads the profile, and closes before the apply: that database was
// not read at all, so the apply waits for a round that has read it.
func TestApplyLeavesWhatTheBrowserHeldLocked(t *testing.T) {
	r := newStickRig(t)
	open := func(m state.Mapping) *sql.DB {
		d, err := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(m.Path, "x.sqlite"), nil))
		if err != nil {
			t.Fatal(err)
		}
		d.SetMaxOpenConns(1)
		return d
	}
	run := func(d *sql.DB, q string) {
		t.Helper()
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	d := open(r.ma)
	run(d, "create table t(v); insert into t values('old')")
	d.Close()
	syncBoth(t, r)
	joined(t, r)
	setK(t, r.ma, "from A", time.Minute)
	if d = open(r.ma); true { // A changes another row of nothing B has: the file is newer on the server
		run(d, "create table other(v)")
		d.Close()
	}
	if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil || out.Conflict != nil {
		t.Fatal(out.Err, out.Conflict)
	}

	release := holdProfileOpen(t, r.mb.Path)
	d = open(r.mb)
	run(d, "pragma locking_mode=exclusive; begin exclusive; update t set v='typed on B'; commit")
	closed := false
	r.onRequest("GET", "/blobs/", func() { closed = true; d.Close(); release() })
	out := r.b.SyncProfile(r.ctx, r.mb)
	r.ms.setFail(nil)
	if out.Err != nil || !closed {
		t.Fatalf("%v, closed meanwhile %v", out.Err, closed)
	}
	syncBoth(t, r)
	d = open(r.mb)
	defer d.Close()
	var v string
	if err := d.QueryRow("select v from t").Scan(&v); err != nil {
		t.Fatal(err)
	}
	listed := len(r.open(t, r.b))
	if v != "typed on B" && listed == 0 {
		t.Fatalf("B has %q, and no conflict says so", v)
	}
}

// One layer is merged and applied, the other is only behind: the second apply must not take the first one's writes for
// the browser's, so one round is enough and one backup per apply is made.
func TestOwnWritesAreNoChange(t *testing.T) {
	r := newStickRig(t)
	native := func(v string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(r.ma.Path, "native-a.dat"), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	native("old")
	syncBoth(t, r)
	joined(t, r)
	setK(t, r.ma, "from A", time.Minute)
	native("new")
	if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil || out.Conflict != nil {
		t.Fatal(out.Err, out.Conflict)
	}
	writePrefs(t, r.mb, `"k", "orig"`, `"shared.pref", "1"`, `"b.pref", "1"`)
	out := r.b.syncOnce(r.ctx, r.mb)
	if out.Err != nil || out.Conflict != nil || out.Applied == nil {
		t.Fatalf("one round was not enough: %v %v, applied %v", out.Err, out.Conflict, out.Applied)
	}
	if b, _ := os.ReadFile(filepath.Join(r.mb.Path, "native-a.dat")); string(b) != "new" || !strings.Contains(prefsText(t, r.mb), "from A") {
		t.Fatal("A's changes did not arrive")
	}
}

// One layer is merged and applied, the next is only behind. The browser runs while that next layer is downloaded, so
// after foxsync's own first write: what it saves then must not be written over (DESIGN section 75).
func TestSecondApplyLeavesWhatWasWrittenDuringTheDownload(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	putFile(t, r.ma, "native-a.dat", "old")
	syncBoth(t, r)
	joined(t, r)
	setK(t, r.ma, "from A", time.Minute)
	putFile(t, r.ma, "native-a.dat", "new from A")
	syncOne(t, r, r.a, r.ma)
	writePrefs(t, r.mb, `"k", "orig"`, `"shared.pref", "1"`, `"b.pref", "1"`)
	wrote := false
	r.ms.setFail(func(_ http.ResponseWriter, q *http.Request) bool {
		if !wrote && q.Method == "GET" && strings.Contains(q.URL.Path, "/blobs/") && strings.Contains(prefsText(t, r.mb), "from A") {
			wrote = true
			putFile(t, r.mb, "native-a.dat", "typed on B")
		}
		return false
	})
	out := r.b.SyncProfile(r.ctx, r.mb)
	r.ms.setFail(nil)
	if out.Err != nil || !wrote {
		t.Fatal(out.Err, wrote)
	}
	syncBoth(t, r)
	got, err := os.ReadFile(filepath.Join(r.mb.Path, "native-a.dat"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "typed on B" && len(r.open(t, r.b)) == 0 {
		t.Fatalf("B has %q, and no conflict says so", got)
	}
}

// The synced bookmarks still wait. The browser is open while the sync reads the profile, and closes (saving a setting)
// before they are written: the restore that writes them must not undo that setting (DESIGN section 75).
func TestPendingBookmarksLeaveWhatWasSavedAtClose(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	writePlaces(t, r.ma, true)
	syncBoth(t, r)
	joined(t, r)
	writePlaces(t, r.mb, false)
	r.mb.BookmarksPending = true
	if err := r.b.updateCfg(func(c *state.Config) error { c.SetMapping(r.mb); return nil }); err != nil {
		t.Fatal(err)
	}
	writePrefs(t, r.mb, `"k", "orig"`, `"shared.pref", "1"`, `"b.pref", "1"`)
	release := holdProfileOpen(t, r.mb.Path)
	closed := false
	r.onRequest("POST", "/commits", func() {
		closed = true
		writePrefs(t, r.mb, `"k", "saved when closing"`, `"shared.pref", "1"`, `"b.pref", "1"`)
		release()
	})
	out := r.b.SyncProfile(r.ctx, r.mb)
	r.ms.setFail(nil)
	if out.Err != nil || !closed {
		t.Fatalf("%v, closed meanwhile %v", out.Err, closed)
	}
	if got := diskK(t, r.mb); got != "saved when closing" {
		t.Fatalf("B's disk has k = %q after the sync (%s)", got, out.Note)
	}
	if r.b.freshMapping(r.mb).BookmarksPending {
		t.Errorf("the bookmarks still wait: %s", out.Note)
	}
	syncBoth(t, r)
	if got := diskK(t, r.ma); got != "saved when closing" {
		t.Errorf("the setting never reached A: %q", got)
	}
}

// The same, saved while that push of its own is under way: the restore has its picture and waits for the next round.
func TestPendingBookmarksWaitForWhatWasSavedDuringTheirPush(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	writePlaces(t, r.ma, true)
	syncBoth(t, r)
	joined(t, r)
	writePlaces(t, r.mb, false)
	r.mb.BookmarksPending = true
	if err := r.b.updateCfg(func(c *state.Config) error { c.SetMapping(r.mb); return nil }); err != nil {
		t.Fatal(err)
	}
	wrote := false
	r.onRequest("POST", "/blobs/check", func() {
		wrote = true
		writePrefs(t, r.mb, `"k", "saved meanwhile"`, `"shared.pref", "1"`, `"b.pref", "0"`)
	})
	err := r.b.applyPendingBookmarks(r.ctx, r.mb)
	r.ms.setFail(nil)
	var ch *ErrChanged
	if !wrote || !errors.As(err, &ch) {
		t.Fatalf("written meanwhile %v, want the restore refused: %v", wrote, err)
	}
	if got := diskK(t, r.mb); got != "saved meanwhile" {
		t.Fatalf("B's disk has k = %q", got)
	}
}

// Something is saved right after an apply, before the profile is fingerprinted as applied: it must still count as a
// change of this computer and be sent.
func TestWriteRightAfterAnApplyIsSent(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	putFile(t, r.ma, "native-a.dat", "old")
	joined(t, r)
	putFile(t, r.ma, "native-a.dat", "new from A")
	syncOne(t, r, r.a, r.ma)
	if _, err := r.b.RestoreProfile(r.ctx, r.mb, RestoreOpts{written: func() { putFile(t, r.mb, "native-a.dat", "typed on B") }}); err != nil {
		t.Fatal(err)
	}
	syncOne(t, r, r.b, r.mb)
	syncOne(t, r, r.a, r.ma)
	got, err := os.ReadFile(filepath.Join(r.ma.Path, "native-a.dat"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "typed on B" {
		t.Fatalf("A has %q: what B saved was never sent", got)
	}
}

// A first transfer (merge) is interrupted by a save after its merge was committed. The retry merges on what this
// computer had sent, so what was saved since is newer than that, not a second value of the same age.
func TestFirstTransferRetryKeepsWhatWasSavedSince(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	syncOne(t, r, r.a, r.ma)
	if err := r.b.St.SetBase(r.mb.Key(), "common", ""); err != nil {
		t.Fatal(err)
	}
	writePrefs(t, r.mb, `"k", "B's own"`, `"b.only", "1"`)
	wrote := false
	r.onRequest("POST", "/commits", func() {
		wrote = true
		writePrefs(t, r.mb, `"k", "B's own"`, `"b.only", "changed when closing"`)
	})
	_, err := r.b.FirstTransfer(r.ctx, r.mb, state.TransferMerge)
	r.ms.setFail(nil)
	var ch *ErrChanged
	if !wrote || !errors.As(err, &ch) {
		t.Fatalf("set-up: written %v, first try %v", wrote, err)
	}
	if _, err := r.b.FirstTransfer(r.ctx, r.mb, state.TransferMerge); err != nil {
		t.Fatal(err)
	}
	syncOne(t, r, r.a, r.ma)
	for dev, m := range map[string]state.Mapping{"A": r.ma, "B": r.mb} {
		p := prefsText(t, m)
		if !strings.Contains(p, `"b.only", "changed when closing"`) || !strings.Contains(p, "shared.pref") {
			t.Errorf("%s:\n%s", dev, p)
		}
	}
	for _, c := range r.open(t, r.b) {
		if c.Key == "b.only" {
			t.Errorf("listed as two values: %+v", c)
		}
	}
}
