package merge

import (
	"encoding/json"
	"testing"

	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

// A change that already lost against this remote head stays lost: its computer (browser still open, base never
// advanced) merges against the same head again and again. It must not be recorded again and must not win later
// because a file got rewritten and looks newer.
func TestLostChangeStaysLostAndIsNotRecordedAgain(t *testing.T) {
	b := mfst(map[string]any{"p": int64(0)})
	l := mfst(map[string]any{"p": int64(1)})
	r := mfst(map[string]any{"p": int64(2)})
	r.Conflicts = []snapshot.ConflictEntry{{Kind: "pref", Key: "p", Kept: "local", Other: json.RawMessage("1"), At: 5, Auto: true, Rule: "pref"}}
	// the loser's file was rewritten since: its time is now the newest
	res := runAt(t, newStore(), b, l, r, Options{LocalAts: map[string]int64{"pref": 9000}, RemoteAt: 1000})
	if res.Manifest.Prefs["p"] != int64(2) {
		t.Fatalf("the lost value won later: %v", res.Manifest.Prefs)
	}
	if len(res.New) != 0 || len(res.Manifest.Conflicts) != 1 {
		t.Fatalf("recorded again: new %+v list %+v", res.New, res.Manifest.Conflicts)
	}
	// the same for a file and a bookmark
	s := newStore()
	fb := &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{"a.css": s.file("base", 1)}}
	fl := &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{"a.css": s.file("local", 90)}}
	fr := &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{"a.css": s.file("remote", 10)}}
	lost, _ := json.Marshal(fl.Files["a.css"])
	fr.Conflicts = []snapshot.ConflictEntry{{Kind: "file", Key: "a.css", Kept: "local", Other: lost, At: 5, Auto: true, Rule: "file"}}
	res = runAt(t, s, fb, fl, fr, Options{})
	got, _ := s.Get(res.Manifest.Files["a.css"].Chunks[0])
	if string(got) != "remote" || len(res.New) != 0 {
		t.Fatalf("file: %s %+v", got, res.New)
	}
}

// A clock that runs ahead must not win everything: remote times count at most up to when the server created the head,
// local times at most up to now.
func TestChangeTimesAreClamped(t *testing.T) {
	b := mfst(map[string]any{"p": int64(0)})
	l := mfst(map[string]any{"p": int64(1)})
	r := mfst(map[string]any{"p": int64(2)})
	l.ChangedAt = map[string]int64{"pref": 2000}
	r.ChangedAt = map[string]int64{"pref": 9_000_000_000} // a clock far in the future
	res := runAt(t, newStore(), b, l, r, Options{RemoteServerAt: 1500})
	if res.Manifest.Prefs["p"] != int64(1) {
		t.Fatalf("a remote clock ahead of the server won: %v", res.Manifest.Prefs)
	}
	l.ChangedAt = map[string]int64{"pref": 9_000_000_000}
	r.ChangedAt = map[string]int64{"pref": 1_699_999_999}
	res = runAt(t, newStore(), b, l, r, Options{Now: 1_700_000_000, RemoteServerAt: 1_699_999_999})
	if res.New[0].KeptAt > 1_700_000_000 {
		t.Fatalf("local time not clamped: %+v", res.New[0])
	}
	// bookmark times too (microseconds)
	bb := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: baseTree()}
	bb.Bookmarks.Nodes["one_________"] = bm("one_________", "toolbar_____", 0, "one", 5)
	bl := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(bb.Bookmarks)}
	br := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(bb.Bookmarks)}
	n := bl.Bookmarks.Nodes["one_________"]
	n.Title, n.Modified = "local", 2_000_000_000 // 2000 s
	bl.Bookmarks.Nodes["one_________"] = n
	n.Title, n.Modified = "remote", 9_000_000_000_000_000 // a clock far ahead
	br.Bookmarks.Nodes["one_________"] = n
	res = runAt(t, newStore(), bb, bl, br, Options{RemoteServerAt: 3000})
	if res.Manifest.Bookmarks.Nodes["one_________"].Title != "remote" {
		// both clamp: local 2000 s, remote 3000 s (the server's time): the remote change is still the newer one
		t.Fatalf("bookmark: %+v", res.Manifest.Bookmarks.Nodes["one_________"])
	}
	bl.Bookmarks.Nodes["one_________"] = places.Node{Parent: "toolbar_____", Type: places.TypeBookmark, Title: "local", URL: "https://one_________.example/", Added: 1, Modified: 4_000_000_000}
	res = runAt(t, newStore(), bb, bl, br, Options{RemoteServerAt: 3000, Now: 1_700_000_000})
	if res.Manifest.Bookmarks.Nodes["one_________"].Title != "local" {
		t.Fatalf("a remote bookmark clock ahead of the server won: %+v", res.Manifest.Bookmarks.Nodes["one_________"])
	}
}

// Only the parts both sides changed are recorded, so swapping puts back nothing else.
func TestPartsOfAConflictAreRecorded(t *testing.T) {
	b := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: baseTree()}
	b.Bookmarks.Nodes["one_________"] = bm("one_________", "toolbar_____", 0, "one", 5)
	l := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	r := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	n := l.Bookmarks.Nodes["one_________"]
	n.Title, n.URL, n.Modified = "L", "https://l.example/", 100
	l.Bookmarks.Nodes["one_________"] = n
	n = r.Bookmarks.Nodes["one_________"]
	n.Title, n.Modified = "R", 200 // the address was not changed here
	r.Bookmarks.Nodes["one_________"] = n
	res := runAt(t, newStore(), b, l, r, Options{})
	if len(res.New) != 1 || len(res.New[0].Parts) != 1 || res.New[0].Parts[0] != "title" {
		t.Fatalf("parts: %+v", res.New)
	}
	if got := res.Manifest.Bookmarks.Nodes["one_________"]; got.Title != "R" || got.URL != "https://l.example/" {
		t.Fatalf("merged: %+v", got)
	}
	lk := func(avatar, theme string) *snapshot.Manifest {
		return &snapshot.Manifest{V: snapshot.ManifestVersion, Layer: "common", Look: &snapshot.Look{Avatar: avatar, ThemeID: theme}}
	}
	res = runAt(t, newStore(), lk("a", "t0"), lk("a2", "t1"), lk("a", "t2"), Options{LocalAts: map[string]int64{"look": 1}, RemoteAt: 9})
	if len(res.New) != 1 || len(res.New[0].Parts) != 1 || res.New[0].Parts[0] != "theme" || res.Manifest.Look.Avatar != "a2" {
		t.Fatalf("look parts: %+v %+v", res.New, res.Manifest.Look)
	}
}

func TestHistoryLoserIsKept(t *testing.T) {
	// the entry for a places.sqlite union exists, holds the loser, is auto and not swappable by kind
	e := snapshot.ConflictEntry{Kind: "history", Key: "places.sqlite", Other: json.RawMessage(`{"mode":420,"mtime":1,"size":3,"chunks":["c"]}`)}
	if _, ok := e.OtherFile(); !ok {
		t.Fatal("the loser file is not reachable from the entry (its chunks would be collected)")
	}
}

// both sides are dated the same way when the manifests carry no change time: by when they were stamped
func TestFallbackTimeIsSymmetric(t *testing.T) {
	b := mfst(map[string]any{"p": int64(0)})
	l := mfst(map[string]any{"p": int64(1)})
	r := mfst(map[string]any{"p": int64(2)})
	l.CreatedAt, r.CreatedAt = 5000, 6000
	res := runAt(t, newStore(), b, l, r, Options{Now: 1_700_000_000, RemoteAt: 6000})
	if res.Manifest.Prefs["p"] != int64(2) {
		t.Fatalf("a computer's own stamp should date its change, not the time of the merge: %v", res.Manifest.Prefs)
	}
}
