package engine

import (
	"bytes"
	"context"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"foxsync/internal/chromium"
	"foxsync/internal/crypt"
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

func (w *fzWorld) item(name string) fzItem { return fzItemNamed(name) }

// bothFindable: after A and B changed the same thing, one value is current and the other is listed with it.
func (w *fzWorld) bothFindable(it fzItem, x, y string) {
	w.t.Helper()
	head, err := w.d[0].e.API.Head(w.ctx, w.d[0].m.LogicalID, it.layer)
	if err != nil {
		w.t.Fatal(err)
	}
	_, _, man, err := w.d[0].e.LoadManifest(w.ctx, w.d[0].m.LogicalID, it.layer, head)
	if err != nil {
		w.t.Fatal(err)
	}
	cur := w.manVals(man)[it.name]
	for _, c := range man.Conflicts {
		if e := fzEntryItem(c); e != nil && e.name == it.name {
			o := w.other(&it, c)
			if (cur == x && o == y) || (cur == y && o == x) {
				return
			}
			w.t.Errorf("conflict holds %q and %q, want %q and %q", cur, o, x, y)
			return
		}
	}
	w.t.Errorf("%s is %q and no conflict lists the other of %q and %q", it.name, cur, x, y)
}

// A file that was kept was never received. When it can be synced again the computer still stands on what it had.
func TestAKeptFileThatSyncsAgain(t *testing.T) {
	for _, item := range []string{"note-all", "css-all", "pref-all", "addonfile-all", "db-all"} {
		for _, mode := range []string{"equal", "only the other changed", "both changed", "deleted here", "while open", "both changed while open", "record damaged"} {
			t.Run(item+"/"+mode, func(t *testing.T) {
				if mode == "deleted here" && (item == "pref-all" || item == "db-all") {
					return
				}
				w := keptWorld(t)
				a, b := w.d[0], w.d[1]
				it := w.item(item)
				big := it.disk()
				if it.kind == "pref" {
					big = "prefs.js"
				}
				p := filepath.Join(a.m.Path, filepath.FromSlash(big))
				had, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				outgrow(t, p)
				w.round(a)
				w.write(b, it, "w7")
				w.write(b, w.item("css-a"), "w6") // the other layer or file moves too
				w.round(b)
				w.wantKept(w.round(a), big)
				shrink := func(b []byte) {
					for _, side := range []string{"-wal", "-shm"} {
						_ = os.Remove(p + side)
					}
					w.put(a, big, b)
				}
				want := "w7"
				var closeBrowser func()
				switch mode {
				case "equal":
					now, err := os.ReadFile(filepath.Join(b.m.Path, filepath.FromSlash(big)))
					if err != nil {
						t.Fatal(err)
					}
					shrink(now)
				case "only the other changed":
					shrink(had)
				case "both changed":
					shrink(had)
					w.write(a, it, "w9")
				case "deleted here":
					if err := os.Remove(p); err != nil {
						t.Fatal(err)
					}
				case "while open", "both changed while open":
					shrink(had)
					if mode != "while open" {
						w.now = w.now.Add(time.Minute) // the newer of the two changes: it wins the first merge
						w.write(a, it, "w9")
					}
					closeBrowser = holdProfileOpen(t, a.m.Path)
				case "record damaged":
					shrink(had)
					for _, layer := range []string{"common", "firefox"} {
						if v, _ := a.e.St.Received(a.m.Key(), layer); v != "" {
							if err := a.e.St.SetReceived(a.m.Key(), layer, "broken"); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				if strings.HasSuffix(mode, "while open") {
					for range 2 {
						if _, err := a.e.PushProfile(w.ctx, a.m); err != nil {
							t.Fatal(err)
						}
					}
					w.round(b) // the other computer takes the merged state and goes on from it
					w.now = w.now.Add(time.Minute)
					w.write(b, it, "w8")
					w.round(b)
					want = "w8"
					closeBrowser()
					if mode != "while open" { // the record alone must do, without the remembered merged state
						a.e.St.DropFoldedAll(a.m.Key())
					}
				}
				w.round(a)
				w.round(b)
				w.round(a)
				if mode == "both changed while open" {
					// the other computer went on from the merged state: nothing to decide between its value and this one's
					head, _ := a.e.API.Head(w.ctx, a.m.LogicalID, it.layer)
					_, _, man, err := a.e.LoadManifest(w.ctx, a.m.LogicalID, it.layer, head)
					if err != nil {
						t.Fatal(err)
					}
					n := 0
					for _, c := range man.Conflicts {
						if e := fzEntryItem(c); e != nil && e.name == item {
							n++
						}
					}
					if n != 1 { // the one between w7 and w9
						t.Errorf("%d conflicts listed: %+v", n, man.Conflicts)
					}
				}
				switch {
				case mode == "both changed":
					w.bothFindable(it, "w7", "w9")
				case mode == "deleted here":
					if got := w.read(b)[item]; got != "w7" {
						t.Errorf("the newer version was removed: %q", got)
					}
				case mode == "record damaged": // what the computer had is unknown: keep both
					w.bothFindable(it, "w7", "w0")
				default:
					for i, d := range w.d[:2] {
						if got := w.read(d)[item]; got != want {
							t.Errorf("computer %d has %q, want %q", i, got, want)
						}
					}
				}
				if got := w.read(a)["css-a"]; got != "w6" {
					t.Errorf("css-a = %q", got)
				}
				for _, r := range w.round(a).Pushed {
					if r.Status != StUnchanged {
						t.Errorf("not settled: %s %s", r.Layer, r.Status)
					}
				}
				for _, layer := range []string{"common", "firefox"} {
					if v, _ := a.e.St.Received(a.m.Key(), layer); v != "" && mode != "both changed" && mode != "deleted here" {
						t.Errorf("the record of %s stayed", layer)
					}
				}
			})
		}
	}
}

// A new file that never synced here, and one the other computer made at the same path.
func TestAKeptFileNeverHad(t *testing.T) {
	for _, mode := range []string{"changed", "deleted"} {
		t.Run(mode, func(t *testing.T) {
			w := keptWorld(t)
			a, b := w.d[0], w.d[1]
			p := filepath.Join(a.m.Path, "notes", "new.txt")
			outgrow(t, p)
			w.put(b, "notes/new.txt", []byte("content w7\n"))
			w.round(b)
			w.wantKept(w.round(a), "notes/new.txt")
			if mode == "changed" {
				w.put(a, "notes/new.txt", []byte("content w9\n"))
			} else if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			w.round(a)
			w.round(b)
			w.round(a)
			got, err := os.ReadFile(filepath.Join(b.m.Path, "notes", "new.txt"))
			if err != nil {
				t.Fatal("removed everywhere: ", err)
			}
			if mode == "deleted" {
				if now, _ := os.ReadFile(p); !bytes.Equal(now, got) || tok(got) != "w7" {
					t.Fatalf("not received: %q %q", now, got)
				}
				return
			}
			head, _ := a.e.API.Head(w.ctx, a.m.LogicalID, "firefox")
			_, _, man, err := a.e.LoadManifest(w.ctx, a.m.LogicalID, "firefox", head)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(man.Conflicts, func(c snapshot.ConflictEntry) bool { return c.Key == "notes/new.txt" }) {
				t.Fatalf("no conflict: %+v", man.Conflicts)
			}
		})
	}
}

// A kept extension package: the whole extension stays, and nothing of it is taken for removed afterwards.
func TestAKeptExtensionThatSyncsAgain(t *testing.T) {
	for _, big := range []string{"extensions/" + fzExt + ".xpi", "extensions.json", "prefs.js"} {
		t.Run(big, func(t *testing.T) {
			w := keptWorld(t)
			a, b := w.d[0], w.d[1]
			p := filepath.Join(a.m.Path, filepath.FromSlash(big))
			had, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			outgrow(t, p)
			w.round(a)
			w.write(b, w.item("addon-all"), "w7")
			w.write(b, w.item("addonfile-all"), "w8")
			w.put(b, fzUdir+"added.json", []byte("content w5\n"))
			w.round(b)
			w.round(a)
			w.put(a, big, had)
			w.round(a)
			w.round(b)
			w.round(a)
			for i, d := range w.d[:2] {
				got := w.read(d)
				if got["addon-all"] != "w7" || got["addonfile-all"] != "w8" {
					t.Errorf("computer %d: %q %q", i, got["addon-all"], got["addonfile-all"])
				}
				if _, err := os.Stat(filepath.Join(d.m.Path, filepath.FromSlash(fzUdir+"added.json"))); err != nil {
					t.Errorf("computer %d: the added file is gone", i)
				}
			}
		})
	}
}

// Chromium's Bookmarks file, kept: bookmarks this computer never saw are not taken for deleted.
func TestAKeptChromiumBookmarksFileIsMerged(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_MAX_FILE_BYTES", strconv.Itoa(keptLimit))
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	srv := httptest.NewServer(ms.handler(t))
	t.Cleanup(srv.Close)
	mk, _ := crypt.NewMasterKey()
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		t.Fatal(err)
	}
	w := &fzWorld{t: t, ctx: context.Background()}
	var d [2]*fzDev
	for i := range d {
		e, m := newDevice(t, srv, keys, string(rune('A'+i)))
		m.Family = "chrome"
		e.Cfg.Mappings[0] = m
		d[i] = &fzDev{e: e, m: m}
	}
	a, b := d[0], d[1]
	path := func(d *fzDev) string { return filepath.Join(d.m.Path, "Bookmarks") }
	add := func(d *fzDev, guid, title string) {
		tree := &places.Tree{Nodes: map[string]places.Node{}}
		old, err := os.ReadFile(path(d))
		if err == nil {
			if tree, err = chromium.DecodeBookmarks(bytes.TrimRight(old, " ")); err != nil {
				t.Fatal(err)
			}
		} else {
			seed, err := os.ReadFile("../chromium/testdata/Bookmarks.json")
			if err != nil {
				t.Fatal(err)
			}
			if tree, err = chromium.DecodeBookmarks(seed); err != nil {
				t.Fatal(err)
			}
		}
		var parent string
		for _, n := range tree.Nodes {
			if n.URL != "" {
				parent = n.Parent
			}
		}
		if guid != "" {
			tree.Nodes[guid] = places.Node{Parent: parent, Type: places.TypeBookmark, Index: len(tree.Nodes), Title: title, URL: "https://example.org/" + title, Added: 1000000, Modified: 1000000}
		}
		out, err := chromium.EncodeBookmarks(tree, old)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path(d), out, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	titles := func(d *fzDev) []string {
		raw, err := os.ReadFile(path(d))
		if err != nil {
			t.Fatal(err)
		}
		tree, err := chromium.DecodeBookmarks(bytes.TrimRight(raw, " "))
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, n := range tree.Nodes {
			if strings.HasPrefix(n.Title, "new-") {
				out[n.Title] = true
			}
		}
		return slices.Sorted(maps.Keys(out))
	}
	add(a, "", "")
	w.round(a)
	if _, err := b.e.RestoreProfile(w.ctx, b.m, RestoreOpts{}); err != nil {
		t.Fatal(err)
	}
	w.round(b)
	had, _ := os.ReadFile(path(a))
	// white space keeps it a valid file
	if err := os.WriteFile(path(a), append(slices.Clone(had), bytes.Repeat([]byte(" "), keptLimit)...), 0o600); err != nil {
		t.Fatal(err)
	}
	w.round(a)
	add(b, "aaaaaaaa-0000-4000-8000-000000000001", "new-theirs")
	w.round(b)
	w.wantKept(w.round(a), "Bookmarks")
	if err := os.WriteFile(path(a), had, 0o600); err != nil {
		t.Fatal(err)
	}
	add(a, "aaaaaaaa-0000-4000-8000-000000000002", "new-mine")
	w.round(a)
	w.round(b)
	w.round(a)
	for i, x := range d {
		if got := titles(x); !slices.Equal(got, []string{"new-mine", "new-theirs"}) {
			t.Errorf("computer %d has %v", i, got)
		}
	}
}

// "Use this computer's copy" makes what can be staged the current version: nothing of it is left to receive.
func TestUsingThisComputersCopyEndsTheRecord(t *testing.T) {
	w := keptWorld(t)
	a := w.d[0]
	p := filepath.Join(a.m.Path, "chrome", "all.css")
	had, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b := w.d[1]
	outgrow(t, p)
	w.round(a)
	w.write(b, w.item("css-all"), "w7")
	w.round(b)
	w.wantKept(w.round(a), "chrome/all.css")
	w.put(a, "chrome/all.css", had)
	if _, err := a.e.UseLocal(w.ctx, a.m.Path); err != nil {
		t.Fatal(err)
	}
	if v, _ := a.e.St.Received(a.m.Key(), "common"); v != "" {
		t.Fatal("the record stayed")
	}
}

// Each request of a sync that applies something fails once, with a file that is kept (too large just then). Afterwards the
// other computer changes everything again: what arrived here is never taken for a change made here, and the change of the
// kept file is no conflict with a version it always had.
func TestAFailedRequestWhileApplying(t *testing.T) {
	all := func(w *fzWorld, v string) {
		w.now = w.now.Add(time.Minute)
		for _, it := range fzItems {
			if it.name != "note-b" {
				w.write(w.d[0], it, v)
			}
		}
		w.round(w.d[0])
	}
	eachRequest(t, 30, func(t *testing.T, n int) {
		w := newFzWorld(t)
		a, b := w.d[0], w.d[1]
		it := w.item("note-b")
		p := filepath.Join(b.m.Path, filepath.FromSlash(it.disk()))
		had, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		outgrow(t, p)
		all(w, "w5")
		w.failIn, w.failD = n, "B"
		b.e.SyncProfile(w.ctx, b.m)
		if w.failIn > 0 { // the sync needs fewer requests than that
			if n <= 10 {
				t.Fatalf("only %d requests: does this still test an apply?", n-1)
			}
			return
		}
		all(w, "w6")
		w.put(b, it.disk(), had)
		w.write(b, it, "w9")
		w.round(b)
		w.round(a)
		w.round(b)
		for i, d := range w.d[:2] {
			for name, got := range w.read(d) {
				if want := map[bool]string{true: "w9", false: "w6"}[name == it.name]; got != want {
					t.Errorf("request %d failed: computer %d has %s %q, want %q", n, i, name, got, want)
				}
			}
		}
		w.noConflicts()
	})
}

// Going back to an old version while a newer one is not here yet: it works, or nothing was changed. (It ended after the
// files were written, and the next round undid it.)
func TestAFailedRequestWhileGoingBack(t *testing.T) {
	eachRequest(t, 20, func(t *testing.T, n int) {
		w := newFzWorld(t)
		a, b := w.d[0], w.d[1]
		it := w.item("note-all")
		old, err := a.e.API.Head(w.ctx, a.m.LogicalID, it.layer)
		if err != nil {
			t.Fatal(err)
		}
		w.write(a, it, "w4")
		w.round(a)
		w.round(b)
		w.write(a, it, "w5")
		w.round(a)
		w.failIn, w.failD = n, "B"
		_, err = b.e.RestoreProfile(w.ctx, b.m, RestoreOpts{Snapshot: old})
		if w.failIn > 0 {
			if err != nil || n <= 5 {
				t.Fatalf("%d requests: %v", n-1, err)
			}
			return
		}
		want, now := "w0", w.read(b)[it.name]
		if err != nil {
			if want = "w5"; now != "w4" { // nothing changed: the next round brings the newest version
				t.Errorf("request %d failed (%v), and the file is %q", n, err, now)
			}
		}
		w.round(b)
		w.round(a)
		for i, d := range w.d[:2] {
			if got := w.read(d)[it.name]; got != want {
				t.Errorf("request %d failed (%v): computer %d has %q, want %q", n, err, i, got, want)
			}
		}
	})
}

// eachRequest runs f for the failure of request 1 to most, side by side.
func eachRequest(t *testing.T, most int, f func(t *testing.T, n int)) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_MAX_FILE_BYTES", strconv.Itoa(keptLimit))
	for n := 1; n <= most; n++ {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			f(t, n)
		})
	}
}

func (w *fzWorld) noConflicts() {
	w.t.Helper()
	a := w.d[0]
	for _, layer := range []string{"common", "firefox"} {
		head, err := a.e.API.Head(w.ctx, a.m.LogicalID, layer)
		if err != nil {
			w.t.Fatal(err)
		}
		_, _, man, err := a.e.LoadManifest(w.ctx, a.m.LogicalID, layer, head)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, c := range man.Conflicts {
			w.t.Errorf("conflict %s %s, though only one computer changed it", c.Kind, c.Key)
		}
	}
}

// The change of a file that had been kept is stored, but the answer is lost: the next change here follows on it.
func TestAKeptFileAndALostAnswer(t *testing.T) {
	for _, item := range []string{"addonfile-b", "note-b"} {
		w := keptWorld(t)
		a, b := w.d[0], w.d[1]
		it := w.item(item)
		p := filepath.Join(b.m.Path, filepath.FromSlash(it.disk()))
		had, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		outgrow(t, p)
		w.write(a, w.item("bookmark-all"), "w1")
		w.write(a, w.item("note-all"), "w1")
		w.round(a)
		w.wantKept(w.round(b), it.disk())
		w.put(b, it.disk(), had)
		w.write(b, it, "w2")
		w.drop = "B"
		b.e.SyncProfile(w.ctx, b.m)
		if w.drop != "" {
			t.Fatal("no commit was stored")
		}
		w.write(b, it, "w3")
		w.round(b)
		w.round(a)
		if got := w.read(a)[item]; got != "w3" {
			t.Errorf("%s is %q on the other computer", item, got)
		}
		w.noConflicts()
	}
}

// A file that was kept is deleted on the other computer. It is small again here while the browser is open: the merge has
// nothing to add to the head, and what the head has must still come, however this computer goes on.
func TestAMergeThatAddsNothingIsStillApplied(t *testing.T) {
	for _, mode := range []string{"closed later", "a quiet round between", "saved before it closes"} {
		t.Run(mode, func(t *testing.T) {
			w := keptWorld(t)
			a, b := w.d[0], w.d[1]
			it := w.item("note-all")
			p := filepath.Join(b.m.Path, filepath.FromSlash(it.disk()))
			had, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			outgrow(t, p)
			w.write(a, it, fzGone)
			w.round(a)
			w.wantKept(w.round(b), it.disk())
			w.write(b, w.item("bookmark-c"), "w1") // its places.sqlite is the head's then: nothing else is left to send
			w.round(b)
			w.put(b, it.disk(), had)
			head, _ := b.e.API.Head(w.ctx, b.m.LogicalID, it.layer)
			closeBrowser := holdProfileOpen(t, b.m.Path)
			w.round(b)
			if now, _ := b.e.API.Head(w.ctx, b.m.LogicalID, it.layer); now != head {
				t.Fatal("something was sent: this does not test a merge that adds nothing")
			}
			ps, err := b.e.StatusProfile(w.ctx, b.m, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range ps.Layers {
				if l.Waits != (l.Layer == it.layer) {
					t.Errorf("status: %s waits %v", l.Layer, l.Waits)
				}
			}
			open := *b.e
			open.Keys = nil // the daemon's engine: only a scoped copy has a profile's keys
			for _, v := range open.BuildVariantReports(w.ctx) {
				if !v.PendingRemote {
					t.Error("the server is told that nothing waits")
				}
			}
			switch mode {
			case "a quiet round between": // the second of them does not even read the files (index.go)
				if runtime.GOOS == "windows" {
					t.Skip("there the databases are read in every round while the browser runs (snapshot/sig_windows.go)")
				}
				time.Sleep(2100 * time.Millisecond) // a file written just now is always read again
				w.round(b)
				if _, ok := b.e.fastUnchanged(w.ctx, b.m, b.e.loadIndex(b.m)); !ok {
					t.Fatal("the files are read again: this does not test the shortcut")
				}
				w.round(b)
			case "saved before it closes":
				w.write(b, w.item("note-c"), "w3")
				w.round(b)
				w.round(a)
			}
			closeBrowser()
			w.round(b)
			w.round(a)
			for i, d := range w.d[:2] {
				if got := w.read(d)[it.name]; got != fzGone {
					t.Errorf("computer %d has the deleted file again: %q", i, got)
				}
			}
			for _, r := range w.round(b).Pushed {
				if r.Status != StUnchanged {
					t.Errorf("not settled: %s %s", r.Layer, r.Status)
				}
			}
			w.noConflicts()
		})
	}
}

// The version this computer last synced is damaged on the server, or its content is gone: the synced version can still be
// taken, and no failed try leaves a backup.
func TestADamagedBaseDoesNotBlockTheSyncedVersion(t *testing.T) {
	for _, layer := range []string{"common", "firefox"} {
		for _, mode := range []string{"damaged", "gone"} {
			t.Run(layer+" "+mode, func(t *testing.T) {
				w := keptWorld(t)
				a, b := w.d[0], w.d[1]
				base, _ := b.e.St.Base(b.m.Key(), layer)
				s, err := b.e.API.GetSnapshot(w.ctx, base)
				if err != nil {
					t.Fatal(err)
				}
				w.write(a, w.item("css-a"), "w5")
				w.write(a, w.item("note-a"), "w5")
				w.round(a)
				w.ms.mu.Lock()
				if mode == "gone" {
					delete(w.ms.blobs, s.ManifestBlob)
				} else {
					c := slices.Clone(w.ms.blobs[s.ManifestBlob])
					c[len(c)/2] ^= 1
					w.ms.blobs[s.ManifestBlob] = c
				}
				w.ms.mu.Unlock()
				dropCache(t, b.e)
				if _, err := b.e.RestoreProfile(w.ctx, b.m, RestoreOpts{}); err != nil {
					t.Fatal(err)
				}
				if got := w.read(b); got["css-a"] != "w5" || got["note-a"] != "w5" {
					t.Errorf("css %q, note %q", got["css-a"], got["note-a"])
				}
				if o := b.e.SyncProfile(w.ctx, b.m); o.Err != nil {
					t.Error(o.Err)
				}
			})
		}
	}
}
