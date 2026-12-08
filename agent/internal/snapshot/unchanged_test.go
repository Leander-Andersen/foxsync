package snapshot

import (
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/policy"
)

// PF-8: a file that already has the content of its entry is neither decrypted nor rewritten by a restore.
func TestMaterialiseSkipsUnchangedFiles(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"chrome/same.css": "same", "chrome/old.css": "old"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	blobs := map[string][]byte{"c-same": []byte("same"), "c-new": []byte("new")}
	asked := map[string]int{}
	man := &Manifest{V: ManifestVersion, Layer: "common", Files: map[string]FileEntry{
		"chrome/same.css": {Mode: 0o644, Size: 4, Chunks: []string{"c-same"}},
		"chrome/old.css":  {Mode: 0o644, Size: 3, Chunks: []string{"c-new"}},
	}}
	res, err := Materialise(ApplyInput{
		ProfileDir: dir, Pol: policy.Embedded(), Layers: map[string]*Manifest{policy.Common: man},
		Blob:      func(id string) ([]byte, error) { asked[id]++; return blobs[id], nil },
		Unchanged: func(rel string, e FileEntry) bool { return rel == "chrome/same.css" },
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 1 || res.Written != 1 || asked["c-same"] != 0 || asked["c-new"] != 1 {
		t.Fatalf("skipped %d written %d asked %v", res.Skipped, res.Written, asked)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "chrome/old.css")); string(b) != "new" {
		t.Fatalf("changed file not written: %q", b)
	}
}
