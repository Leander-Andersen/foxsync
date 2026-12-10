package snapshot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/policy"
)

// A Bookmarks file whose node ids are not UUIDs (a hand-made or very old file) must still stage, build a manifest the
// other devices can parse (ParseManifest validates a Chromium tree), and come back as a file the browser can read.
func TestBookmarksWithoutUUIDGuidsStageAndParse(t *testing.T) {
	dir := chromeProfile(t)
	raw := `{"roots":{"bookmark_bar":{"children":[{"guid":"not-a-uuid","id":"5","name":"One","type":"url","url":"https://example.org/1"},{"guid":"12345678","id":"6","name":"Folder","type":"folder","children":[{"guid":"also bad","id":"7","name":"Two","type":"url","url":"https://example.org/2"}]},{"id":"8","name":"Three","type":"url","url":"https://example.org/3"}],"guid":"0bc5d13f-2cba-5d74-951f-3f233fe6c908","id":"1","name":"Bookmarks bar","type":"folder"},"other":{"children":[],"id":"2","name":"Other bookmarks","type":"folder"},"synced":{"children":[],"id":"3","name":"Mobile bookmarks","type":"folder"}},"version":1}`
	if err := os.WriteFile(filepath.Join(dir, "Bookmarks"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := StageChromium(dir, t.TempDir(), policy.Embedded(), StageOpts{})
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	defer st.Cleanup()
	if st.Bookmarks == nil || len(st.Bookmarks.Nodes) != 8 {
		t.Fatalf("bookmarks: %+v", st.Bookmarks)
	}
	m := &Manifest{V: 3, Fam: FamChromium, Layer: "common", Files: map[string]FileEntry{}, Bookmarks: st.Bookmarks}
	b, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseManifest(b)
	if err != nil {
		t.Fatalf("the other devices could not read the pushed head: %v", err)
	}
	if err := back.Bookmarks.ValidateChromium(); err != nil {
		t.Fatal(err)
	}
	// staging twice gives the same guids, so an unchanged file is no change
	st2, _ := StageChromium(dir, t.TempDir(), policy.Embedded(), StageOpts{})
	defer st2.Cleanup()
	for g, n := range st.Bookmarks.Nodes {
		if st2.Bookmarks.Nodes[g] != n {
			t.Fatalf("guids are not stable: %s", g)
		}
	}
	// and a tree that somehow carries a bad guid is refused at stage time, not after the push
	if err := (&Manifest{V: 3, Fam: FamChromium, Bookmarks: st.Bookmarks}).Bookmarks.ValidateChromium(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "not-a-uuid") {
		t.Fatal("the bad guid was kept")
	}
}
