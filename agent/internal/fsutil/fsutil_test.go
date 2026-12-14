package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSafeRel(t *testing.T) {
	for _, ok := range []string{"a", "a/b.txt", "chrome/userChrome.css", ".hidden/x"} {
		if _, err := SafeRel(ok); err != nil {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "/etc/passwd", "../x", "a/../b", "a//b", "./a", "a/", "a\\b", "a/.."} {
		if _, err := SafeRel(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestResolveUnderRefusesSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("cannot make a symlink here (Windows needs a privilege or developer mode; junctions are tested apart): %v", err)
	}
	if _, err := ResolveUnder(root, "link/x"); err == nil {
		t.Fatal("followed a symlink out of the profile")
	}
	if p, err := ResolveUnder(root, "new/dir/file"); err != nil || p != filepath.Join(root, "new/dir/file") {
		t.Fatalf("%v %v", p, err)
	}
}

func TestWriteFileAtomicMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits mean nothing on Windows")
	}
	p := filepath.Join(t.TempDir(), "s")
	if err := WriteFileAtomic(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode())
	}
	if ents, _ := os.ReadDir(filepath.Dir(p)); len(ents) != 1 {
		t.Fatal("temp file left behind")
	}
}
