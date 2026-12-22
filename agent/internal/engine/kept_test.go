package engine

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"foxsync/internal/snapshot"
)

const keptLimit = 2 << 20

func keptWorld(t *testing.T) *fzWorld {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_MAX_FILE_BYTES", strconv.Itoa(keptLimit))
	return newFzWorld(t)
}

// outgrow makes a file larger than the size limit, keeping what it holds, and returns its bytes.
func outgrow(t *testing.T, path string) []byte {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	err = f.Truncate(keptLimit + 4096)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (w *fzWorld) round(d *fzDev) SyncOutcome {
	w.t.Helper()
	o := d.e.SyncProfile(w.ctx, d.m)
	if o.Err != nil || o.Conflict != nil {
		w.t.Fatal(o.Err, o.Conflict)
	}
	return o
}

func (w *fzWorld) wantKept(o SyncOutcome, rel string) {
	w.t.Helper()
	if o.Applied == nil || o.Applied.Apply == nil || !strings.Contains(strings.Join(o.Applied.Apply.Kept, "\n"), rel+" (") {
		w.t.Fatalf("%s is not named as kept: %+v", rel, o.Applied)
	}
}

// Applying what another computer synced never overwrites or removes a file that is too large to sync.
func TestApplyingLeavesAFileThatIsTooLarge(t *testing.T) {
	for name, c := range map[string]struct {
		rel    string
		remote []string // the items the other computer changes
	}{
		"a file":                 {"notes/all.txt", []string{"note-all", "css-all"}},
		"a database":             {"content-prefs.sqlite", []string{"db-all", "css-all"}},
		"a new file":             {"notes/new-here.txt", []string{"note-all"}},
		"an extension's package": {"extensions/" + fzExt + ".xpi", []string{"addon-all", "addonfile-all"}},
		"an extension's file":    {fzUdir + "keep-all.json", []string{"addonfile-all"}},
		"a new extension file":   {fzUdir + "new-here.bin", []string{"addonfile-all"}},
		"the extension list":     {"extensions.json", []string{"addon-all", "addonfile-all"}},
		"the bookmark database":  {"places.sqlite", []string{"bookmark-all", "note-all"}},
	} {
		t.Run(name, func(t *testing.T) {
			var items []fzItem
			for _, n := range c.remote {
				for _, it := range fzItems {
					if it.name == n {
						items = append(items, it)
					}
				}
			}
			if len(items) != len(c.remote) { // names are checked so a case cannot silently test nothing
				var all []string
				for _, it := range fzItems {
					all = append(all, it.name)
				}
				t.Fatalf("no such item in %v: %v", all, c.remote)
			}
			w := keptWorld(t)
			a, b := w.d[0], w.d[1]
			p := filepath.Join(a.m.Path, filepath.FromSlash(c.rel))
			var big []byte
			if c.rel == "places.sqlite" { // a real database, so that writing bookmarks into it does not shrink it
				w.sqlExec(a, c.rel, fmt.Sprintf("CREATE TABLE local_only (b BLOB); INSERT INTO local_only VALUES (zeroblob(%d))", keptLimit+4096))
				big, _ = os.ReadFile(p)
			} else {
				big = outgrow(t, p)
			}
			w.round(a) // nothing to say about the big file: the base entry stays
			for _, it := range items {
				w.write(b, it, "w7")
			}
			w.round(b)
			o := w.round(a)
			now, err := os.ReadFile(p)
			if err != nil {
				t.Fatal("removed: ", err)
			}
			if c.rel == "places.sqlite" { // bookmarks are merged into it; it is never replaced
				if len(now) < len(big) {
					t.Fatalf("replaced: %d bytes, was %d", len(now), len(big))
				}
				w.sqlExec(a, c.rel, "SELECT count(*) FROM local_only")
				if got := w.read(a)["bookmark-all"]; got != "w7" {
					t.Errorf("the bookmark did not arrive: %q", got)
				}
			} else if !bytes.Equal(now, big) {
				t.Fatalf("overwritten: %d bytes, was %d", len(now), len(big))
			}
			w.wantKept(o, c.rel)
			// the kept file is not a change, a conflict or a removal of this computer
			for _, r := range w.round(a).Pushed {
				if r.Status != StUnchanged {
					t.Errorf("the next push of %s: %s %s", r.Layer, r.Status, r.Detail)
				}
			}
			st, err := a.e.StatusProfile(w.ctx, a.m, true)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range st.Layers {
				if *l.Changed {
					t.Errorf("%s reads as changed here", l.Layer)
				}
			}
			before := w.read(b)
			w.round(b)
			for k, v := range w.read(b) {
				if before[k] != v {
					t.Errorf("the other computer: %s became %q, was %q", k, v, before[k])
				}
			}
			for _, it := range items {
				if got := w.read(b)[it.name]; got != "w7" {
					t.Errorf("the other computer: %s is %q", it.name, got)
				}
			}
		})
	}
}

// A restore of an old version chosen by the person keeps the file too, and says so.
func TestRestoringAnOldVersionLeavesAFileThatIsTooLarge(t *testing.T) {
	w := keptWorld(t)
	a := w.d[0]
	old, err := a.e.API.Head(w.ctx, a.m.LogicalID, "common")
	if err != nil {
		t.Fatal(err)
	}
	w.write(a, fzItemNamed("pref-all"), "w5")
	w.round(a)
	p := filepath.Join(a.m.Path, "chrome", "all.css")
	big := outgrow(t, p)
	rr, err := a.e.RestoreProfile(w.ctx, a.m, RestoreOpts{Snapshot: old})
	if err != nil {
		t.Fatal(err)
	}
	if now, err := os.ReadFile(p); err != nil || !bytes.Equal(now, big) {
		t.Fatal("overwritten or removed", err)
	}
	if got := w.read(a)["pref-all"]; got != "w0" {
		t.Fatalf("the rest was not restored: %q", got)
	}
	if !strings.Contains(strings.Join(rr.Apply.Kept, "\n"), "chrome/all.css (") {
		t.Fatalf("not named: %v", rr.Apply.Kept)
	}
}

// Restoring old bookmarks rewrites places.sqlite, which is of the browser's own layer. That layer's state after the
// restore is remembered with the kept file counted as the snapshot's, or the next push would take it for a change.
func TestABookmarkRestoreDoesNotMakeTheKeptFileAChange(t *testing.T) {
	w := keptWorld(t)
	a := w.d[0]
	old, err := a.e.API.Head(w.ctx, a.m.LogicalID, "common")
	if err != nil {
		t.Fatal(err)
	}
	w.write(a, fzItemNamed("bookmark-all"), "w5")
	w.round(a)
	outgrow(t, filepath.Join(a.m.Path, "notes", "all.txt"))
	w.round(a)
	if _, err := a.e.RestoreProfile(w.ctx, a.m, RestoreOpts{Snapshot: old}); err != nil {
		t.Fatal(err)
	}
	for _, r := range w.round(a).Pushed {
		if r.Layer != "common" && r.Status != StUnchanged {
			t.Errorf("%s: %s %s", r.Layer, r.Status, r.Detail)
		}
	}
}

// The same for a file that is there but cannot be staged.
func TestApplyingLeavesAFileThatCannotBeStaged(t *testing.T) {
	w := keptWorld(t)
	a, b := w.d[0], w.d[1]
	p := filepath.Join(a.m.Path, "content-prefs.sqlite")
	bad := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{7}, 4000)...)
	for _, side := range []string{"-wal", "-shm"} {
		_ = os.Remove(p + side)
	}
	if err := os.WriteFile(p, bad, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p+"-wal", nil, 0o644); err != nil { // so it is backed up, not copied as it is
		t.Fatal(err)
	}
	st, err := snapshot.Stage(a.m.Path, t.TempDir(), a.e.Pol)
	if err != nil {
		t.Fatal(err)
	}
	if st.Unstageable()["content-prefs.sqlite"] == "" {
		t.Fatal("setup: the database can be staged")
	}
	st.Cleanup()
	w.round(a)
	w.write(b, fzItemNamed("db-all"), "w7")
	w.round(b)
	o := w.round(a)
	if now, err := os.ReadFile(p); err != nil || !bytes.Equal(now, bad) {
		t.Fatal("overwritten or removed", err)
	}
	w.wantKept(o, "content-prefs.sqlite")
}
