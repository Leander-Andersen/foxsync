package snapshot

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/policy"
)

// A restore that fails half-way has written the same files every time: those before the failing one, by path.
func TestMaterialiseWritesInPathOrder(t *testing.T) {
	names := []string{"chrome/a.css", "chrome/b.css", "chrome/c.css", "chrome/d.css", "chrome/e.css", "chrome/f.css", "chrome/g.css", "chrome/h.css"}
	for run := 0; run < 8; run++ {
		prof := t.TempDir()
		files := map[string]FileEntry{}
		for _, n := range names {
			files[n] = FileEntry{Mode: 0o644, MTime: 1, Size: 1, Chunks: []string{n}}
		}
		_, err := Materialise(ApplyInput{ProfileDir: prof, Pol: policy.Embedded(), Layers: map[string]*Manifest{policy.Common: {V: 1, Layer: policy.Common, Files: files}},
			Blob: func(id string) ([]byte, error) {
				if id == names[4] {
					return nil, errors.New("gone")
				}
				return []byte("x"), nil
			}})
		if err == nil {
			t.Fatal("no error")
		}
		for i, n := range names {
			if _, err := os.Stat(filepath.Join(prof, filepath.FromSlash(n))); (err == nil) != (i < 4) {
				t.Fatalf("run %d: %s written: %v", run, n, err == nil)
			}
		}
	}
}
