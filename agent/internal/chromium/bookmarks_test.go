package chromium

import (
	"os"
	"strings"
	"testing"

	"foxsync/internal/places"
)

// testdata/Bookmarks.json was written by Chromium 156 (scratch profile, made through the bookmarks API of a test
// extension): the stored checksum is the browser's own.
func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/Bookmarks.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestChecksumMatchesBrowser(t *testing.T) {
	b := fixture(t)
	if got, want := Checksum(b), StoredChecksum(b); got != want || got == "" {
		t.Fatalf("checksum %q, browser wrote %q", got, want)
	}
}

func TestDecodeBookmarks(t *testing.T) {
	tr, err := DecodeBookmarks(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.ValidateChromium(); err != nil {
		t.Fatal(err)
	}
	b, f := tr.Counts()
	if b != 4 || f != 1 {
		t.Fatalf("counts %d bookmarks %d folders", b, f)
	}
	var work string
	for g, n := range tr.Nodes {
		if n.Title == "Work" {
			work = g
			if n.Parent != "toolbar_____" || n.Type != places.TypeFolder || n.Index != 0 {
				t.Fatalf("Work: %+v", n)
			}
		}
	}
	kids := tr.Children(work)
	if len(kids) != 2 || tr.Nodes[kids[0]].Title != "Example åø" || tr.Nodes[kids[1]].URL != "https://example.org/b?x=1&y=2" {
		t.Fatalf("children of Work: %v", kids)
	}
	if tr.Nodes[kids[0]].Added <= 0 || tr.Nodes[kids[0]].Added > 4_000_000_000_000_000 {
		t.Fatalf("added %d is not a Unix microsecond time", tr.Nodes[kids[0]].Added)
	}
	for _, g := range tr.Children("unfiled_____") {
		if tr.Nodes[g].Title != "Other one" {
			t.Fatalf("unfiled: %+v", tr.Nodes[g])
		}
	}
}

func TestEncodeBookmarksRoundTrip(t *testing.T) {
	src := fixture(t)
	tr, _ := DecodeBookmarks(src)
	out, err := EncodeBookmarks(tr, src)
	if err != nil {
		t.Fatal(err)
	}
	if Checksum(out) != StoredChecksum(out) {
		t.Fatal("encoded file has a wrong checksum")
	}
	// writing back onto the file it was read from keeps the ids, so the checksum is the browser's
	if StoredChecksum(out) != StoredChecksum(src) {
		t.Fatalf("checksum %s, browser's %s", StoredChecksum(out), StoredChecksum(src))
	}
	tr2, err := DecodeBookmarks(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr2.Nodes) != len(tr.Nodes) {
		t.Fatalf("%d nodes, want %d", len(tr2.Nodes), len(tr.Nodes))
	}
	for g, n := range tr.Nodes {
		if tr2.Nodes[g] != n {
			t.Fatalf("%s: %+v != %+v", g, tr2.Nodes[g], n)
		}
	}
	if !strings.Contains(string(out), `"meta_info"`) {
		t.Fatal("meta_info of the local bookmarks was lost")
	}
}

func TestEncodeWithoutLocalFileAndNewNodes(t *testing.T) {
	src := fixture(t)
	tr, _ := DecodeBookmarks(src)
	tr.Nodes["11111111-2222-4333-8444-555555555555"] = places.Node{Parent: "toolbar_____", Type: places.TypeBookmark, Index: 2, Title: "New <&> \U0001F600", URL: "https://example.org/new", Added: 1_700_000_000_000_000}
	out, err := EncodeBookmarks(tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	if Checksum(out) != StoredChecksum(out) {
		t.Fatal("checksum does not match")
	}
	tr2, err := DecodeBookmarks(out)
	if err != nil {
		t.Fatal(err)
	}
	n := tr2.Nodes["11111111-2222-4333-8444-555555555555"]
	if n.Title != "New <&> \U0001F600" || n.Parent != "toolbar_____" || n.Added != 1_700_000_000_000_000 {
		t.Fatalf("new node: %+v", n)
	}
	// unique ids
	ids := map[string]bool{}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, `"id":`) {
			if ids[l] {
				t.Fatalf("duplicate id line %s", l)
			}
			ids[l] = true
		}
	}
}

func TestDecodeSkipsBrokenAndDerivesGuids(t *testing.T) {
	raw := `{"roots":{"bookmark_bar":{"children":[{"name":"No guid","type":"url","url":"https://example.org/x","id":"5"},{"name":"Empty","type":"url","url":""},{"name":"Odd","type":"separator"}],"name":"Bookmarks bar","type":"folder","id":"1"},"other":{"children":[],"type":"folder","name":"Other","id":"2"},"synced":{"children":[],"type":"folder","name":"M","id":"3"}},"version":1}`
	tr, err := DecodeBookmarks([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.ValidateChromium(); err != nil {
		t.Fatal(err)
	}
	if b, _ := tr.Counts(); b != 1 {
		t.Fatalf("%d bookmarks", b)
	}
	tr2, _ := DecodeBookmarks([]byte(raw))
	for g := range tr.Nodes {
		if _, ok := tr2.Nodes[g]; !ok {
			t.Fatal("derived guids are not stable")
		}
	}
}
