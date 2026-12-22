package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// Two new profiles reserved back to back (within the same millisecond) keep two backups of Local State: the second
// must not overwrite the first, which is the only copy of the state before both changes.
func TestReserveChromiumProfileKeepsEveryBackup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Local State"), []byte(`{"profile":{"info_cache":{}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Work", "Shop", "Alice"} {
		if _, err := reserveChromiumProfile(root, name); err != nil {
			t.Fatal(err)
		}
	}
	m, _ := filepath.Glob(filepath.Join(root, "Local State.foxsync-bak-*"))
	if len(m) != 3 {
		t.Fatalf("%d backups for 3 changes: %v", len(m), m)
	}
	first, err := os.ReadFile(m[0])
	if err != nil || string(first) != `{"profile":{"info_cache":{}}}` {
		t.Fatalf("the oldest backup is not the original Local State: %q %v", first, err)
	}
}
