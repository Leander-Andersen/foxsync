//go:build windows

package platform

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain lets the test binary double as a program that just waits, so a copy of it can run from a long path.
func TestMain(m *testing.M) {
	if os.Getenv("FOXSYNC_TEST_WAIT") == "1" {
		time.Sleep(20 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A browser installed under a path longer than MAX_PATH (260) must still be recognised by its image name.
func TestImageNameOfProgramUnderLongPath(t *testing.T) {
	dir := t.TempDir()
	for len(dir) < 300 {
		dir = filepath.Join(dir, strings.Repeat("d", 40))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "browser.exe")
	src, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := os.Create(exe)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	src.Close()
	dst.Close()
	c := exec.Command(exe)
	c.Env = append(os.Environ(), "FOXSYNC_TEST_WAIT=1")
	if err := c.Start(); err != nil {
		t.Skipf("this system cannot start a program from a %d-character path: %v", len(exe), err)
	}
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	img, err := ImageName(c.Process.Pid)
	if err != nil {
		t.Fatalf("ImageName: %v", err)
	}
	if !strings.EqualFold(strings.TrimPrefix(img, `\\?\`), exe) {
		t.Fatalf("image %q, want %q (len %d)", img, exe, len(exe))
	}
	t.Logf("path length %d recognised", len(img))
}
