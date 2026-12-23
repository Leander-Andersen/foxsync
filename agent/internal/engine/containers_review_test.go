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
			w.put(1, ctDocOf(5, "1:Home"))
			w.sync(1, 0)
		}
		w.put(1, ctDocOf(6, "1:Home", "6:Mail"))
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
	_ = filepath.Walk(w.d[0].m.Path, func(p string, _ os.FileInfo, _ error) error { return os.Chtimes(p, old, old) })
	w.sync(0, 0, 0)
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
		t.Skip("no request after the backup")
	}
}
