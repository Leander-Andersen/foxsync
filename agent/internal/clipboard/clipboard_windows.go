//go:build windows

package clipboard

import (
	"errors"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
)

var (
	user32      = windows.NewLazySystemDLL("user32.dll")
	procOpen    = user32.NewProc("OpenClipboard")
	procClose   = user32.NewProc("CloseClipboard")
	procEmpty   = user32.NewProc("EmptyClipboard")
	procSetData = user32.NewProc("SetClipboardData")
	kernel32    = windows.NewLazySystemDLL("kernel32.dll")
	procAlloc   = kernel32.NewProc("GlobalAlloc")
	procLock    = kernel32.NewProc("GlobalLock")
	procUnlock  = kernel32.NewProc("GlobalUnlock")
	procFree    = kernel32.NewProc("GlobalFree")
)

// Copy puts text on the Windows clipboard (CF_UNICODETEXT).
func Copy(text string) error {
	// OpenClipboard with no owner window ties the clipboard to the calling thread: every call below must run on it
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	u, err := syscall.UTF16FromString(text)
	if err != nil {
		return err
	}
	opened := false
	for i := 0; i < 10 && !opened; i++ { // another program may hold the clipboard for a moment
		r, _, _ := procOpen.Call(0)
		opened = r != 0
		if !opened {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !opened {
		return errors.New("the clipboard is in use by another program")
	}
	defer procClose.Call()
	if r, _, e := procEmpty.Call(); r == 0 {
		return callErr("EmptyClipboard", e)
	}
	h, _, e := procAlloc.Call(gmemMoveable, uintptr(len(u)*2))
	if h == 0 {
		return callErr("GlobalAlloc", e)
	}
	p, _, e := procLock.Call(h)
	if p == 0 {
		procFree.Call(h)
		return callErr("GlobalLock", e)
	}
	// p is the address of the locked global block, memory Go never manages or moves; reading it through &p avoids a
	// uintptr-to-pointer conversion (the block stays valid until GlobalUnlock).
	dst := *(*unsafe.Pointer)(unsafe.Pointer(&p))
	copy(unsafe.Slice((*uint16)(dst), len(u)), u)
	procUnlock.Call(h)
	if r, _, e := procSetData.Call(cfUnicodeText, h); r == 0 { // on success the system owns the memory
		procFree.Call(h)
		return callErr("SetClipboardData", e)
	}
	return nil
}

// callErr turns the error of a failed Win32 call into a clear one: GetLastError can be 0 (the call failed without
// setting it), and the Errno(0) the syscall layer hands back must not be returned as an "error" that prints as success.
func callErr(what string, e error) error {
	var en syscall.Errno
	if e == nil || (errors.As(e, &en) && en == 0) {
		return errors.New(what + " failed (no error code from Windows)")
	}
	return errors.New(what + " failed: " + e.Error())
}
