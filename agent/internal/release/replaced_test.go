package release

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestReplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("replaced() compares with /proc/self/exe by file identity and the executable bit; Windows uses changedSince (windows_test.go)")
	}
	dir := t.TempDir()
	run := filepath.Join(dir, "running") // stands for /proc/self/exe
	exe := filepath.Join(dir, "foxsync")
	mk := func(p, content string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	mk(run, "old", 0o755)
	if err := os.Link(run, exe); err != nil { // the path still names the running file
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if replaced(run, exe, later) {
		t.Fatal("same file reported as replaced")
	}
	if replaced(run, "", later) || replaced(run, filepath.Join(dir, "missing"), later) {
		t.Fatal("empty or missing path reported as replaced")
	}
	// replace by rename, the way the updater does
	mk(exe+".new", "new", 0o755)
	if err := os.Rename(exe+".new", exe); err != nil {
		t.Fatal(err)
	}
	if !replaced(run, exe, later) {
		t.Fatal("renamed-over binary not detected")
	}
	if replaced(run, exe, time.Now()) {
		t.Fatal("a file written a moment ago may still be being written; must wait")
	}
	// non-executable or empty replacements are ignored
	mk(exe+".new", "new", 0o644)
	_ = os.Rename(exe+".new", exe)
	if replaced(run, exe, later) {
		t.Fatal("non-executable file counted")
	}
	mk(exe+".new", "", 0o755)
	_ = os.Rename(exe+".new", exe)
	if replaced(run, exe, later) {
		t.Fatal("empty file counted")
	}
	if replaced(filepath.Join(dir, "no-self"), exe, later) {
		t.Fatal("unreadable self reported as replaced")
	}
}
