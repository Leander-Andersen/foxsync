package doctor

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/state"
)

// How long something has been waiting comes from the last push or sync of the copy that went through, never from the
// times of files.
func TestHowLongFollowsTheLastGoodRound(t *testing.T) {
	change := func(r *rig, m state.Mapping) { r.prefs(m, "https://changed.example.org/") }
	cases := []struct {
		name    string
		set     func(r *rig, m state.Mapping)
		want    Status
		message string
	}{
		{"uploads of an open profile fail for 8 hours, settings rewritten just now", func(r *rig, m state.Mapping) {
			r.browser(m, true)
			r.aged(m, 8*time.Hour)
			change(r, m)
		}, Warn, "gone through for 8 hours"},
		{"a row written into an old database just after a round", func(r *rig, m state.Mapping) {
			p := filepath.Join(m.Path, "content-prefs.sqlite")
			db := database(r.t, p, "old")
			r.t.Cleanup(func() { db.Close() })
			r.browser(m, true)
			r.sync(m)
			old := time.Now().Add(-5 * time.Hour)
			if err := os.Chtimes(p, old, old); err != nil {
				r.t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO t VALUES('new')"); err != nil {
				r.t.Fatal(err)
			}
		}, Pass, "waiting to go up"},
		{"a removed file, no round for 9 hours", func(r *rig, m state.Mapping) {
			removedFile(r, m)
			if err := r.st.SetTime("sync", m.Key(), time.Now().Add(-9*time.Hour).UnixMilli()); err != nil {
				r.t.Fatal(err)
			}
		}, Warn, "gone through for 9 hours"},
		{"a removed file, just after a round", removedFile, Pass, "waiting to go up"},
		{"a pause was just lifted", func(r *rig, m state.Mapping) {
			change(r, m)
			r.aged(m, long)
			for _, p := range []bool{true, false} {
				if err := r.st.SetUserPaused(p); err != nil {
					r.t.Fatal(err)
				}
			}
		}, Pass, "waiting to go up"},
		{"the pause of the account was just lifted", func(r *rig, m state.Mapping) {
			change(r, m)
			r.aged(m, long)
			for _, p := range []bool{true, false} {
				if err := r.st.SaveSyncSettings(state.SyncSettingsCache{Paused: p}); err != nil {
					r.t.Fatal(err)
				}
			}
		}, Pass, "waiting to go up"},
		{"no round is recorded", func(r *rig, m state.Mapping) {
			change(r, m)
			if err := r.st.SetTime("sync", m.Key(), 0); err != nil {
				r.t.Fatal(err)
			}
		}, Warn, "Could not be checked: no successful push or sync"},
		{"nothing waits and no round is recorded", func(r *rig, m state.Mapping) {
			if err := r.st.SetTime("sync", m.Key(), 0); err != nil {
				r.t.Fatal(err)
			}
		}, Pass, "In sync"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			m := r.healthy()
			c.set(r, m)
			rep := r.run()
			if got, msgs := layers(rep); got != c.want || !strings.Contains(msgs, c.message) {
				t.Fatalf("want %s with %q, got %s\n%s", c.want, c.message, got, dump(rep))
			}
		})
	}
}

func removedFile(r *rig, m state.Mapping) {
	r.t.Helper()
	p := filepath.Join(m.Path, "handlers.json")
	write(r.t, p, "{}")
	r.sync(m)
	if err := os.Remove(p); err != nil {
		r.t.Fatal(err)
	}
}

// A sync, and a push of the background sync, record the copy; a failed or conflicted round does not.
func TestRoundsAreRecordedPerCopy(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	if r.st.Time("sync", m.Key()) == 0 {
		t.Fatal("a sync recorded nothing for the copy")
	}
	for _, note := range []func(){func() { r.engine().NotePushed(m) }, func() { r.engine().NoteRound(m) }} {
		if err := r.st.SetTime("sync", m.Key(), 0); err != nil {
			t.Fatal(err)
		}
		note()
		if r.st.Time("sync", m.Key()) == 0 {
			t.Fatal("not recorded")
		}
	}
}

// S1: a database nobody changed is not waiting, however the browser stands now and stood at the upload.
func TestAnUntouchedDatabaseIsNotAChange(t *testing.T) {
	for _, c := range []struct {
		name         string
		upload, then bool // browser open
		rawBase      bool // uploaded by b.5 or older with the browser closed: the raw file
	}{
		{"uploaded closed, then opened", false, true, false},
		{"uploaded open, then closed", true, false, false},
		{"raw base, closed", false, false, true},
		{"raw base, open", false, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			m := r.healthy()
			p := filepath.Join(m.Path, "content-prefs.sqlite")
			db, err := sql.Open("sqlite", p)
			if err != nil {
				t.Fatal(err)
			}
			for _, q := range []string{"CREATE TABLE t(x)", "INSERT INTO t VALUES('a')"} {
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			db.Close()
			r.browser(m, c.upload)
			r.sync(m)
			if c.rawBase {
				r.rawBase(m, "content-prefs.sqlite")
			}
			r.browser(m, c.then)
			old := time.Now().Add(-5 * time.Hour)
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
			if err := r.st.SetTime("sync", m.Key(), old.UnixMilli()); err != nil {
				t.Fatal(err)
			}
			rep := r.run()
			if got, msgs := layers(rep); got != Pass || strings.Contains(msgs, "waiting") {
				t.Fatalf("got %s\n%s", got, dump(rep))
			}
			ps, err := r.engine().StatusProfile(testCtx(), m, true)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range ps.Layers {
				if l.Changed == nil || *l.Changed {
					t.Fatalf("status --changes: %s changed", l.Layer)
				}
			}
		})
	}
}

// rawBase turns the layer that holds rel into one an older version uploaded: the entry is the raw file.
func (r *rig) rawBase(m state.Mapping, rel string) {
	r.t.Helper()
	raw, err := os.ReadFile(filepath.Join(m.Path, rel))
	if err != nil {
		r.t.Fatal(err)
	}
	for _, layer := range []string{"common", m.Family} {
		base, _ := r.st.Base(m.Key(), layer)
		e := r.engine()
		e.Keys = r.keys
		_, _, man, err := e.LoadManifest(testCtx(), m.LogicalID, layer, base)
		if err != nil {
			r.t.Fatal(err)
		}
		entry, ok := man.Files[rel]
		if !ok {
			continue
		}
		id := r.keys.BlobID(raw)
		if len(entry.Chunks) == 1 && entry.Chunks[0] == id {
			r.t.Fatal("the upload already held the raw bytes")
		}
		entry.Chunks, entry.Size = []string{id}, int64(len(raw))
		man.Files[rel] = entry
		b, err := man.Marshal()
		if err != nil {
			r.t.Fatal(err)
		}
		r.put(id, raw)
		r.put(r.keys.BlobID(b), b)
		sid := ulid(900)
		r.mu.Lock()
		r.snaps[sid] = map[string]any{"id": sid, "profile_id": r.pid, "layer": layer, "device_id": ulid(9), "created_at": 1, "size": 1, "manifest_blob": r.keys.BlobID(b)}
		r.mu.Unlock()
		r.setHead(r.pid, layer, sid)
		if err := r.st.SetBase(m.Key(), layer, sid); err != nil {
			r.t.Fatal(err)
		}
		return
	}
	r.t.Fatal("no layer holds " + rel)
}

func (r *rig) put(id string, plain []byte) {
	r.t.Helper()
	ct, err := r.keys.SealBlob(plain)
	if err != nil {
		r.t.Fatal(err)
	}
	r.mu.Lock()
	r.blobs[id] = ct
	r.mu.Unlock()
}

// M1: what the staging could not take as it is, is said.
func TestStagingWarningsAreShown(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(t *testing.T, profile string)
		says  string
	}{
		"a file over the limit": {func(t *testing.T, profile string) {
			p := filepath.Join(profile, "handlers.json")
			write(t, p, "{}")
			if err := os.Truncate(p, 513<<20); err != nil {
				t.Fatal(err)
			}
		}, "too large"},
		"a garbled list of extensions": {func(t *testing.T, profile string) {
			write(t, filepath.Join(profile, "extensions.json"), "{")
		}, "extensions.json could not be parsed"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			m := r.healthy()
			c.spoil(t, m.Path)
			rep := r.run()
			if x := r.want(rep, "sync.skipped_files", Warn); !strings.Contains(x.Message, c.says) {
				t.Fatal(x.Message)
			}
		})
	}
}

// M3: once something was committed, a refused file only may still be waiting.
func TestAQuotaNoteAfterACommitIsAWarning(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	r.prefs(m, "https://changed.example.org/")
	now := time.Now()
	if err := r.st.SaveQuotaNote(&state.QuotaNote{Quota: "storage_bytes", Message: "Storage quota reached.", Passed: true, At: now.UnixMilli(), RetryAt: now.Add(15 * time.Minute).UnixMilli(), Copies: []string{m.Key()}}); err != nil {
		t.Fatal(err)
	}
	r.want(r.run(), "sync.quota", Warn)
}

// M5: no room, no copy; and the copies a killed doctor left are removed after a day.
func TestTheTemporaryFolder(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	r.env.TempDir = t.TempDir()
	old, fresh, other := filepath.Join(r.env.TempDir, "foxsync-doctor-1"), filepath.Join(r.env.TempDir, "foxsync-doctor-2"), filepath.Join(r.env.TempDir, "something-else")
	for _, d := range []string{old, fresh, other} {
		write(t, filepath.Join(d, "f"), "x")
	}
	day := time.Now().Add(-25 * time.Hour)
	for _, d := range []string{old, other} {
		if err := os.Chtimes(d, day, day); err != nil {
			t.Fatal(err)
		}
	}
	r.env.FreeSpace = func(string) (int64, bool) { return 1 << 20, true }
	rep := r.run()
	x := find(rep, "sync.layer")
	if len(x) != 1 || !x[0].Unchecked || !strings.Contains(x[0].Message, "MB free") {
		t.Fatal(dump(rep))
	}
	for d, stays := range map[string]bool{old: false, fresh: true, other: true} {
		if _, err := os.Stat(d); (err == nil) != stays {
			t.Fatalf("%s: stays %v, %v", filepath.Base(d), stays, err)
		}
	}
	r.env.FreeSpace = nil
	r.env.fill()
	if got, _ := layers(r.run()); got != Pass {
		t.Fatalf("with the real free space of %s: %s", m.Path, got)
	}
}
