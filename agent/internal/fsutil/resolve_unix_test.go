//go:build !windows

package fsutil

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Anything that is not a plain file or folder on the way (a junction on Windows shows up as irregular; here a named
// pipe stands in for such an entry) must not be followed or written through.
func TestResolveUnderRefusesIrregularEntries(t *testing.T) {
	root := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o600); err != nil {
		t.Skip("no mkfifo here")
	}
	if _, err := ResolveUnder(root, "pipe/x"); err == nil {
		t.Fatal("a pipe on the way must be refused")
	}
	if _, err := ResolveUnder(root, "pipe"); err == nil {
		t.Fatal("a pipe as the target must be refused")
	}
	os.WriteFile(filepath.Join(root, "plain"), nil, 0o600)
	if _, err := ResolveUnder(root, "plain"); err != nil {
		t.Fatalf("a regular file is fine: %v", err)
	}
	os.Mkdir(filepath.Join(root, "dir"), 0o700)
	if _, err := ResolveUnder(root, "dir/new"); err != nil {
		t.Fatalf("a folder on the way is fine: %v", err)
	}
}
