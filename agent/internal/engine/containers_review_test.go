package engine

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"foxsync/internal/merge"
	"foxsync/internal/policy"
	"foxsync/internal/state"
)

func (w *ctWorld) css(i int, s string) {
	dir := filepath.Join(w.d[i].m.Path, "chrome")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "userChrome.css"), []byte(s), 0o600)
}

func (w *ctWorld) list(i int) string {
	b, _ := os.ReadFile(filepath.Join(w.d[i].m.Path, containersFile))
	return string(b)
}

// ctSynced is two computers with the same containers, Shop (6) and Work (7), and logins in them.
func ctSynced(t *testing.T) *ctWorld {
	w := newCtWorld(t, 2)
	w.put(0, ctDocOf(7, "1:Home", "6:Shop", "7:Work"))
	w.css(0, "x{}")
	w.sync(0)
	w.restore(1, "")
	for i := range w.d {
		w.login(i, 6, "Shop")
		w.login(i, 7, "Work")
	}
	w.sync(1, 0)
	return w
}

func (w *ctWorld) old(on bool) {
	for _, d := range w.d {
		d.e.plainContainers = on
	}
}

func TestContainersDamagedListIsNotSynced(t *testing.T) {
	for _, c := range []string{"", "garbage", `{"version":5,"identities":[{"userContextId":1,"na`, "missing", `{"version":5,"lastUserContextId":7,"identities":null}`} {
		w := ctSynced(t)
		p := filepath.Join(w.d[1].m.Path, containersFile)
		if c == "missing" {
			_ = os.Remove(p)
		} else {
			_ = os.WriteFile(p, []byte(c), 0o600)
		}
		w.sync(1, 0, 1)
		w.sound(0, "Home", "Shop", "Work")
		if len(w.d[1].e.SkippedRecorded(w.d[1].m)) == 0 {
			t.Errorf("%q: nothing is shown", c)
		}
	}
	// a damaged one an older version put on the server is not applied
	w := ctSynced(t)
	w.d[0].e.plainContainers = true
	_ = os.WriteFile(filepath.Join(w.d[0].m.Path, containersFile), []byte("garbage"), 0o600)
	w.sync(0, 1)
	w.sound(1, "Home", "Shop", "Work")
}

func TestContainersBrowserStartsListOver(t *testing.T) {
	for _, between := range []bool{false, true} {
		w := ctSynced(t)
		ctCookies(t, w.d[1], `DELETE FROM moz_cookies`) // Firefox clears them with the reset
		if between {
			w.reset(1, ctDocOf(5, "1:Home"))
			w.sync(1, 0)
		}
		w.reset(1, ctDocOf(6, "1:Home", "6:Mail"))
		w.login(1, 6, "Mail")
		w.sync(1, 0, 1, 0)
		w.sound(0, "Home", "Mail", "Shop", "Work")
		w.sound(1, "Home", "Mail", "Shop", "Work")
	}
}

func TestContainersListNotLeftUnderAnOpenBrowser(t *testing.T) {
	w := ctSynced(t)
	d := w.d[1]
	was := w.list(1)
	rec, _ := d.e.loadContainers(d.m)
	doc := diskContainers(d.m.Path)
	doc.Raise(20)
	release := holdProfileOpen(t, d.m.Path)
	defer release()
	var open *ErrInUse
	if err := d.e.writeList(d.m, &rec, doc); !errors.As(err, &open) {
		t.Fatal(err)
	}
	if w.list(1) != was {
		t.Errorf("the open browser's list was changed: %s", w.list(1))
	}
}

// A container the open browser did not get leaves nothing behind: the next one it makes is another container.
func TestContainersNumberNotPlacedIsForgotten(t *testing.T) {
	w := ctSynced(t)
	d := w.d[1]
	rec, _ := d.e.loadContainers(d.m)
	doc := diskContainers(d.m.Path)
	rec.At(9).ID = "0123456789abcdef01234567"
	rec.SetSynced(9, 9)
	release := holdProfileOpen(t, d.m.Path)
	defer release()
	_ = d.e.writeList(d.m, &rec, doc, 9)
	if now, _ := d.e.loadContainers(d.m); now.Slots[9] != nil {
		t.Errorf("%+v", now.Slots[9])
	}
}

// A record that cannot be saved leaves the list alone, so nothing is there twice afterwards.
func TestContainersRecordIsSavedBeforeTheList(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("folder permissions")
	}
	w := ctSynced(t)
	w.put(0, ctDocOf(8, "1:Home", "6:Shop", "7:Work", "8:Bank"))
	w.sync(0)
	d := w.d[1]
	var dir string
	_ = filepath.Walk(d.e.St.Env.DataDir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.IsDir() && fi.Name() == "folded" {
			dir = p
		}
		return nil
	})
	was := w.list(1)
	_ = os.Chmod(dir, 0o500)
	_, err := d.e.RestoreProfile(context.Background(), d.m, RestoreOpts{})
	_ = os.Chmod(dir, 0o700)
	if err == nil || w.list(1) != was {
		t.Fatalf("err %v, list %s", err, w.list(1))
	}
	w.sync(1, 0, 1, 0)
	w.sound(1, "Bank", "Home", "Shop", "Work")
}

func TestContainersEditedDefaultsAtTheFirstLink(t *testing.T) {
	for _, intent := range []string{state.TransferAdopt, state.TransferMerge} {
		for _, other := range []string{"Banken", "Jobb"} {
			w := newCtWorld(t, 2)
			w.put(0, ctDocOf(5, "1:Home", "2:Jobb"))
			w.login(0, 2, "Jobb")
			w.css(0, "x{}")
			w.sync(0)
			w.put(1, ctDocOf(5, "1:Home", "2:"+other))
			w.login(1, 2, other)
			if _, err := w.d[1].e.FirstTransfer(context.Background(), w.d[1].m, intent); err != nil {
				t.Fatal(err)
			}
			w.sync(1, 0, 1, 0)
			want := []string{"Home", "Jobb"}
			if other != "Jobb" {
				want = append(want, other)
			}
			w.sound(0, slices.Clone(want)...)
			w.sound(1, slices.Clone(want)...)
		}
	}
}

// Computers that synced with a version without ids see no change at the update, also when they look first.
func TestContainersUpdateFromOldVersion(t *testing.T) {
	for _, look := range []bool{false, true} {
		w := newCtWorld(t, 2)
		w.old(true)
		w.put(0, ctDocOf(8, "1:Home", "6:Shop", "7:Work", "8:Work"))
		w.css(0, "x{}")
		w.sync(0)
		w.restore(1, "")
		w.sync(1, 0)
		for i, d := range w.d {
			if _, ok := d.e.loadContainers(d.m); ok {
				t.Fatalf("computer %d: a record before the update", i)
			}
		}
		was := []string{w.names(0), w.names(1)}
		w.old(false)
		if look {
			for _, d := range w.d {
				if _, err := d.e.StatusProfile(context.Background(), d.m, true); err != nil {
					t.Fatal(err)
				}
				if _, ok := d.e.loadContainers(d.m); ok {
					t.Fatal("looking saved a record")
				}
			}
		}
		n := w.srv.n
		w.sync(0, 1, 0, 1)
		if got := []string{w.names(0), w.names(1)}; !slices.Equal(got, was) {
			t.Errorf("look %v: %v, was %v", look, got, was)
		}
		if w.srv.n > n+1 {
			t.Errorf("look %v: %d commits", look, w.srv.n-n)
		}
	}
}

func TestContainersFileVersionIsNotRaised(t *testing.T) {
	w := ctSynced(t)
	w.put(0, strings.Replace(ctDocOf(7, "1:Home", "6:Shop", "7:Work"), `"version":5`, `"version":6`, 1))
	w.sync(0, 1)
	if d, _ := ctRead(t, w.d[1]); d.Version != 5 {
		t.Errorf("version %d", d.Version)
	}
}

func TestContainersQuietProfileIsNotStagedAgain(t *testing.T) {
	w := newCtWorld(t, 1)
	writePrefs(t, w.d[0].m, `"browser.tabs.warnOnClose", false`)
	w.put(0, ctDocOf(6, "6:Shop"))
	old := time.Now().Add(-time.Hour)
	settle := func() {
		_ = filepath.Walk(w.d[0].m.Path, func(p string, _ os.FileInfo, _ error) error { return os.Chtimes(p, old, old) })
	}
	settle()
	w.sync(0) // writes the list once (the raised counter)
	settle()
	w.sync(0, 0)
	d := w.d[0]
	if _, ok := d.e.fastUnchanged(context.Background(), d.m, d.e.loadIndex(d.m)); !ok {
		t.Error("an unchanged profile is staged again")
	}
}

// A container renamed on the computer that updated first is the same one on the next.
func TestContainersRenameBetweenTwoUpdates(t *testing.T) {
	w := newCtWorld(t, 2)
	w.old(true)
	w.put(0, ctDocOf(7, "1:Home", "6:Shop", "7:Work"))
	w.css(0, "x{}")
	w.sync(0)
	w.restore(1, "")
	for i := range w.d {
		w.login(i, 7, "Work")
	}
	w.sync(1, 0)
	w.d[0].e.plainContainers = false
	w.sync(0)
	w.put(0, strings.Replace(w.list(0), `"name":"Work"`, `"name":"Job"`, 1))
	w.sync(0)
	before, _ := w.d[0].e.loadContainers(w.d[0].m)
	w.d[1].e.plainContainers = false
	w.sync(1, 0, 1)
	after, _ := w.d[1].e.loadContainers(w.d[1].m)
	if a, b := before.Slots[7].ID, after.Slots[7].ID; a != b {
		t.Errorf("the renamed container has another id: %s, was %s", b, a)
	}
	for i := range w.d {
		doc, _ := ctRead(t, w.d[i])
		if got := w.names(i); got != "1:Home 6:Shop 7:Job" {
			t.Errorf("computer %s: %s (%+v)", fzDev2Name(i), got, doc.Identities)
		}
		if ck := ctCookies(t, w.d[i], ""); ck["^userContextId=7 Work"] == "" {
			t.Errorf("computer %s: the login moved: %v", fzDev2Name(i), ck)
		}
	}
}

// A browser that starts while the backup is written stops the apply before anything is written.
func TestContainersBrowserStartsAfterTheBackup(t *testing.T) {
	w := ctSynced(t)
	w.put(0, ctDocOf(8, "1:Home", "6:Shop", "7:Work", "8:Bank"))
	w.sync(0)
	b := w.d[1]
	was := w.list(1)
	before, _ := os.ReadDir(b.e.St.BackupDir())
	var release func()
	w.srv.fail = func(http.ResponseWriter, *http.Request) bool {
		if now, _ := os.ReadDir(b.e.St.BackupDir()); release == nil && len(now) > len(before) {
			release = holdProfileOpen(t, b.m.Path)
		}
		return false
	}
	_, err := b.e.RestoreProfile(context.Background(), b.m, RestoreOpts{})
	if release != nil {
		defer release()
		if err == nil || w.list(1) != was {
			t.Fatalf("err %v, list %s", err, w.list(1))
		}
	} else {
		t.Fatal("no request after the backup")
	}
}

// A write of the list that fails keeps the ids of the containers that are in the profile already, marked or not.
func TestContainersUndoKeepsWhatIsThere(t *testing.T) {
	w := ctSynced(t)
	d := w.d[1]
	rec, _ := d.e.loadContainers(d.m)
	for _, s := range rec.Slots {
		s.In = false // as right after the update, or after a lost record
	}
	id := rec.Slots[7].ID
	rec.At(9).ID = "0123456789abcdef01234567"
	rec.SetSynced(9, 9)
	release := holdProfileOpen(t, d.m.Path)
	defer release()
	_ = d.e.writeList(d.m, &rec, diskContainers(d.m.Path), 6, 7, 9)
	now, _ := d.e.loadContainers(d.m)
	if now.Slots[7] == nil || now.Slots[7].ID != id || now.Slots[9] != nil {
		t.Errorf("7: %+v, 9: %+v", now.Slots[7], now.Slots[9])
	}
}

// As many containers as before in a list started over: the counter foxsync had raised says so.
func TestContainersListStartsOverAndCountsAsFar(t *testing.T) {
	w := ctSynced(t) // the first computer is one whose list was never written by an apply
	for i := range w.d {
		if d, _ := ctRead(t, w.d[i]); d.Last < merge.ListGap {
			t.Fatalf("computer %s: counter %d", fzDev2Name(i), d.Last)
		}
	}
	head := w.headList()
	if strings.Contains(head, `"lastUserContextId":1000`) {
		t.Error("the gap is synced: " + head)
	}
	n := w.srv.n
	w.sync(0, 1, 0, 1)
	if w.srv.n != n {
		t.Errorf("%d commits with nothing changed", w.srv.n-n)
	}
	ctCookies(t, w.d[0], `DELETE FROM moz_cookies`)
	w.reset(0, ctDocOf(7, "1:Home", "6:Mail", "7:News"))
	w.login(0, 6, "Mail")
	w.login(0, 7, "News")
	w.sync(0, 1, 0, 1)
	for i := range w.d {
		w.sound(i, "Home", "Mail", "News", "Shop", "Work")
	}
}

// A number with data on this computer, left by an older version, is not given out again.
func TestContainersCounterPassesNumbersWithData(t *testing.T) {
	w := newCtWorld(t, 1)
	w.put(0, ctDocOf(6, "6:Shop"))
	w.login(0, 1500, "left")
	w.sync(0)
	if d, _ := ctRead(t, w.d[0]); d.Last < 1500 {
		t.Errorf("counter %d", d.Last)
	}
}

// "Use the synced version" on a fresh computer brings no untouched container of Firefox's back, unless it holds data.
func TestContainersFreshComputerAddsNoDefaults(t *testing.T) {
	const fresh = `{"version":5,"lastUserContextId":5,"identities":[{"userContextId":1,"l10nId":"p"},{"userContextId":2,"l10nId":"w"},{"userContextId":3,"l10nId":"b"}]}`
	w := newCtWorld(t, 2)
	w.put(0, ctDocOf(6, "1:Privat", "6:Shop")) // 1 edited, 2 and 3 deleted
	w.css(0, "x{}")
	w.sync(0)
	w.put(1, fresh)
	ctCookies(t, w.d[1], `INSERT INTO moz_cookies (originAttributes, name, value) VALUES ('^userContextId=3','a','b')`)
	if _, err := w.d[1].e.FirstTransfer(context.Background(), w.d[1].m, state.TransferAdopt); err != nil {
		t.Fatal(err)
	}
	w.sync(1, 0, 1, 0)
	for i := range w.d {
		doc, _ := ctRead(t, w.d[i])
		var got []string
		for _, c := range doc.Identities {
			got = append(got, c.Name)
		}
		slices.Sort(got)
		if want := []string{"", "Privat", "Shop"}; !slices.Equal(got, want) { // the one without a name is 3
			t.Errorf("computer %s: %q", fzDev2Name(i), got)
		}
	}
}

// A list that is gone at the first sync after the update is no deletion.
func TestContainersListGoneAtTheUpdate(t *testing.T) {
	w := newCtWorld(t, 2)
	w.old(true)
	w.put(0, ctDocOf(6, "1:Home", "6:Shop"))
	w.css(0, "x{}")
	w.sync(0)
	w.restore(1, "")
	w.sync(1, 0)
	w.old(false)
	_ = os.Remove(filepath.Join(w.d[1].m.Path, containersFile))
	w.css(1, "y{}")
	w.sync(1)
	if w.headList() == "" {
		t.Error("the list is gone from the newest version")
	}
}

// Without a record, what was last synced says more about a number than the newest version does.
func TestContainersLastSyncedBeforeNewest(t *testing.T) {
	w := ctSynced(t)
	w.put(0, ctDocOf(8, "1:Home", "6:Store", "7:Work", "8:Shop"))
	w.sync(0)
	b := w.d[1]
	b.e.St.DropFolded(b.m.Key(), containersRecord)
	w.sync(1, 0, 1)
	if got := w.names(1); !strings.HasPrefix(got, "6:Store 7:Work ") {
		t.Error(got)
	}
}

// A list started over between the look at the profile and its staging is not sent.
func TestContainersListStartsOverWhileStaging(t *testing.T) {
	w := ctSynced(t)
	d := w.d[1]
	w.reset(1, ctDocOf(6, "1:Home", "6:Mail"))
	st, err := d.e.stage(d.m, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	if st.Files[containersFile] != nil || len(st.SkippedFor(policy.Common)) == 0 {
		t.Error("the new list is staged under the old record")
	}
}

// headList is the containers.json of the newest common snapshot; "" when it has none.
func (w *ctWorld) headList() string {
	w.t.Helper()
	d := w.d[0]
	_, _, man, err := d.e.LoadHeadManifest(context.Background(), d.m.LogicalID, policy.Common, w.head())
	if err != nil {
		w.t.Fatal(err)
	}
	doc, err := d.e.manifestContainers(context.Background(), man)
	if err != nil {
		w.t.Fatal(err)
	}
	if doc == nil {
		return ""
	}
	return string(doc.Marshal())
}

// The same change made on two computers at different times is one snapshot: a file's time alone is nothing to commit.
func TestSameChangeAtAnotherTimeIsNotCommittedAgain(t *testing.T) {
	w := newCtWorld(t, 2)
	w.css(0, "x{}")
	w.sync(0)
	w.restore(1, "")
	w.sync(1, 0, 1)
	for i, age := range []time.Duration{time.Hour, time.Minute} {
		w.css(i, "y{}")
		at := time.Now().Add(-age)
		if err := os.Chtimes(filepath.Join(w.d[i].m.Path, "chrome", "userChrome.css"), at, at); err != nil {
			t.Fatal(err)
		}
	}
	n := w.srv.n
	w.sync(0, 1, 0, 1)
	if w.srv.n != n+1 {
		t.Errorf("%d commits for one change", w.srv.n-n)
	}
}
