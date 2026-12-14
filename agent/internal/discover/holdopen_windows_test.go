//go:build windows

package discover

import (
	"path/filepath"
	"syscall"
	"testing"
)

// holdProfileOpen (release lets go again) makes dir look like a profile a running browser has open: Firefox keeps parent.lock open with a
// share mode of 0 while it runs. The handle is closed when the test ends.
func holdProfileOpen(t *testing.T, dir string) (release func()) {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(filepath.Join(dir, "parent.lock"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.CREATE_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	release = func() {
		if !closed {
			closed = true
			_ = syscall.CloseHandle(h)
		}
	}
	t.Cleanup(release)
	return release
}
