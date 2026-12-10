package merge

import (
	"os"
	"testing"

	"foxsync/internal/chromium"
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

func chromeTree(t *testing.T) *places.Tree {
	t.Helper()
	b, err := os.ReadFile("../chromium/testdata/Bookmarks.json")
	if err != nil {
		t.Fatal(err)
	}
	tr, err := chromium.DecodeBookmarks(b)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func copyTree(t *places.Tree) *places.Tree {
	o := &places.Tree{Nodes: map[string]places.Node{}}
	for g, n := range t.Nodes {
		o.Nodes[g] = n
	}
	return o
}

func man(tr *places.Tree, prefs map[string]any) *snapshot.Manifest {
	return &snapshot.Manifest{V: 3, Fam: snapshot.FamChromium, Layer: "common", Bookmarks: tr, Prefs: prefs, Files: map[string]snapshot.FileEntry{}}
}

// Chromium bookmarks and settings go through the same three-way merge as the Firefox ones (DESIGN section 50, 53).
func TestMergeChromiumBookmarksAndPrefs(t *testing.T) {
	base := chromeTree(t)
	var docs string
	for g, n := range base.Nodes {
		if n.Title == "Docs" {
			docs = g
		}
	}
	l, r := copyTree(base), copyTree(base)
	const gl, gr = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	l.Nodes[gl] = places.Node{Parent: "toolbar_____", Type: places.TypeBookmark, Index: 5, Title: "Local add", URL: "https://example.org/l", Added: 1_700_000_000_000_000, Modified: 1_700_000_000_000_000}
	r.Nodes[gr] = places.Node{Parent: "toolbar_____", Type: places.TypeBookmark, Index: 6, Title: "Remote add", URL: "https://example.org/r", Added: 1_700_000_001_000_000, Modified: 1_700_000_001_000_000}
	// local edits the title of Docs, remote deletes it: the edit wins (edit beats delete)
	n := l.Nodes[docs]
	n.Title = "Docs (edited)"
	l.Nodes[docs] = n
	delete(r.Nodes, docs)
	res, err := Merge(man(base, map[string]any{"a": `1`, "b": `1`}), man(l, map[string]any{"a": `2`, "b": `1`}), man(r, map[string]any{"a": `1`, "b": `3`}), Options{Now: 1_800_000_000})
	if err != nil {
		t.Fatal(err)
	}
	out := res.Manifest
	if out.Fam != snapshot.FamChromium {
		t.Fatalf("family lost: %q", out.Fam)
	}
	if _, ok := out.Bookmarks.Nodes[gl]; !ok {
		t.Error("local add lost")
	}
	if _, ok := out.Bookmarks.Nodes[gr]; !ok {
		t.Error("remote add lost")
	}
	if got := out.Bookmarks.Nodes[docs].Title; got != "Docs (edited)" {
		t.Errorf("edit must beat delete, got %q", got)
	}
	if out.Prefs["a"] != `2` || out.Prefs["b"] != `3` {
		t.Errorf("prefs merge per setting: %v", out.Prefs)
	}
	if err := out.Bookmarks.ValidateChromium(); err != nil {
		t.Fatal(err)
	}
	// the merged tree can be written as a Bookmarks file the browser accepts
	b, err := chromium.EncodeBookmarks(out.Bookmarks, nil)
	if err != nil || chromium.Checksum(b) != chromium.StoredChecksum(b) {
		t.Fatalf("encode: %v", err)
	}
}

func TestMergeChromiumSameSettingNewestWinsAndIsListed(t *testing.T) {
	base := chromeTree(t)
	res, err := Merge(man(base, map[string]any{"a": `1`}), man(base, map[string]any{"a": `2`}), man(base, map[string]any{"a": `3`}), Options{Now: 1_800_000_000, LocalAts: map[string]int64{"pref": 100}, RemoteAt: 200})
	if err != nil {
		t.Fatal(err)
	}
	if res.Manifest.Prefs["a"] != `3` {
		t.Errorf("newest change wins: %v", res.Manifest.Prefs)
	}
	if len(res.New) != 1 || res.New[0].Kind != "pref" || res.New[0].Rule != "pref" || !res.New[0].Auto {
		t.Errorf("the loser must be listed: %+v", res.New)
	}
}
