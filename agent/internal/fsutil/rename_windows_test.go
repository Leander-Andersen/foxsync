package fsutil

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A file somebody has open for a moment (a virus scanner) is replaced as soon as they are done.
func TestRenameWaitsForAnOpenFile(t *testing.T) {
	d := t.TempDir()
	from, to := filepath.Join(d, "new"), filepath.Join(d, "old")
	for _, p := range []string{from, to} {
		if err := os.WriteFile(p, []byte(filepath.Base(p)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(to)
	if err != nil {
		t.Fatal(err)
	}
	if os.Rename(from, to) == nil {
		t.Skip("this Windows replaces an open file")
	}
	go func() { time.Sleep(150 * time.Millisecond); f.Close() }()
	if err := Rename(from, to); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(to); string(b) != "new" {
		t.Fatalf("got %q", b)
	}
}
