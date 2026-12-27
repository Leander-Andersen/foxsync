//go:build windows

package desktop

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A Start menu shortcut is a file that only the shell's ShellLink object writes: it is asked for it through COM.
var (
	clsidShellLink   = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidShellLinkW    = windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidPersistFile   = windows.GUID{Data1: 0x0000010b, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	coCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
)

// positions in the objects' function tables (IUnknown first)
const (
	comQueryInterface       = 0
	comRelease              = 2
	linkSetWorkingDirectory = 9
	linkSetArguments        = 11
	linkSetPath             = 20
	fileSave                = 6
)

type comObject struct{ table *[32]uintptr }

func (o *comObject) call(method int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(o.table[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(hr) < 0 {
		return fmt.Errorf("error 0x%08X", uint32(hr))
	}
	return nil
}

// writeShortcut makes (or replaces) the .lnk file lnk that starts target with args in dir.
func writeShortcut(lnk, target, args, dir string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const sFalse = syscall.Errno(1) // already initialised on this thread: still to be undone
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil || errors.Is(err, sFalse) {
		defer windows.CoUninitialize()
	}
	var link, file *comObject
	const inProcess = 1
	hr, _, _ := coCreateInstance.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, inProcess,
		uintptr(unsafe.Pointer(&iidShellLinkW)), uintptr(unsafe.Pointer(&link)))
	if int32(hr) < 0 {
		return fmt.Errorf("error 0x%08X", uint32(hr))
	}
	defer func() { _ = link.call(comRelease) }()
	for _, s := range []struct {
		method int
		value  string
	}{{linkSetPath, target}, {linkSetArguments, args}, {linkSetWorkingDirectory, dir}} {
		p, err := windows.UTF16PtrFromString(s.value)
		if err != nil {
			return err
		}
		if err := link.call(s.method, uintptr(unsafe.Pointer(p))); err != nil {
			return err
		}
		runtime.KeepAlive(p)
	}
	if err := link.call(comQueryInterface, uintptr(unsafe.Pointer(&iidPersistFile)), uintptr(unsafe.Pointer(&file))); err != nil {
		return err
	}
	defer func() { _ = file.call(comRelease) }()
	p, err := windows.UTF16PtrFromString(lnk)
	if err != nil {
		return err
	}
	err = file.call(fileSave, uintptr(unsafe.Pointer(p)), 1)
	runtime.KeepAlive(p)
	return err
}
