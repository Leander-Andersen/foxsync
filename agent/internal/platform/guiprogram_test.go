package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestGUIProgram(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two programs")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	os.WriteFile(src, []byte("package main\nfunc main() {}\n"), 0o600)
	for flags, want := range map[string]bool{"": false, "-H=windowsgui": true} {
		out := filepath.Join(dir, "p"+flags+".exe")
		cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-ldflags", flags, "-o", out, src)
		cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("no Go to build with: %v %s", err, b)
		}
		if got := GUIProgram(out); got != want {
			t.Errorf("%q: %v", flags, got)
		}
	}
	if GUIProgram(src) || GUIProgram(filepath.Join(dir, "missing")) {
		t.Error("not a program")
	}
}
