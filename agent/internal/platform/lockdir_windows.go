package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
)

// LockDir waits until this process alone works on the programs in dir; unlock ends that. A named mutex, which Windows
// frees when its owner ends; it belongs to a thread, so the goroutine stays on one until unlock.
func LockDir(dir string) (unlock func(), err error) {
	sum := sha256.Sum256([]byte(strings.ToLower(dir)))
	name, err := windows.UTF16PtrFromString(`Local\foxsync-install-` + hex.EncodeToString(sum[:8]))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, err
	}
	runtime.LockOSThread()
	ev, err := windows.WaitForSingleObject(h, 10*60*1000)
	if ev != windows.WAIT_OBJECT_0 && ev != windows.WAIT_ABANDONED {
		runtime.UnlockOSThread()
		_ = windows.CloseHandle(h)
		if err == nil {
			err = errors.New("another installation or update of foxsync is still running")
		}
		return nil, err
	}
	return func() {
		_ = windows.ReleaseMutex(h)
		_ = windows.CloseHandle(h)
		runtime.UnlockOSThread()
	}, nil
}
