//go:build !windows

// Mode bits mean nothing on Windows: there foxsync relies on the per-user profile folder ACL (see owner_windows.go).

package fsutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMkdirPrivateTightensExistingDir(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "data")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := MkdirPrivate(dir); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %o", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(parent); fi.Mode().Perm() != 0o755 {
		t.Fatalf("parent was changed to %o", fi.Mode().Perm())
	}
}

func TestMkdirPrivateLeavesSymlinkAlone(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "t")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "l")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := MkdirPrivate(link); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o755 {
		t.Fatalf("the symlink target was changed to %o", fi.Mode().Perm())
	}
}

func TestTightenFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "k")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := TightenFile(p); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %o", fi.Mode().Perm())
	}
	if err := TightenFile(p + ".missing"); err != nil {
		t.Fatal(err)
	}
}
