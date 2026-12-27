package platform

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// A DLL beside the program is not found by its name any more, also without our own care.
func TestSystemDLLsOnly(t *testing.T) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(sys, "version.dll"))
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const name = "foxsync-test-beside.dll"
	if err := os.WriteFile(filepath.Join(filepath.Dir(exe), name), b, 0o644); err != nil {
		t.Fatal(err)
	}
	SystemDLLsOnly()
	if h, err := syscall.LoadLibrary(name); err == nil {
		_ = syscall.FreeLibrary(h)
		t.Fatal("a DLL was loaded from the program's folder")
	}
}
