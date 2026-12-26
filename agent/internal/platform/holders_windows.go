//go:build windows

package platform

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Restart Manager (rstrtmgr.dll) tells which processes have a file open. It is the documented way to ask that
// without walking the system handle table.
var (
	rstrtmgr             = windows.NewLazySystemDLL("rstrtmgr.dll")
	procRmStartSession   = rstrtmgr.NewProc("RmStartSession")
	procRmRegisterRes    = rstrtmgr.NewProc("RmRegisterResources")
	procRmGetList        = rstrtmgr.NewProc("RmGetList")
	procRmEndSession     = rstrtmgr.NewProc("RmEndSession")
	procRmShutdown       = rstrtmgr.NewProc("RmShutdown")
	errorMoreData        = uintptr(234) // ERROR_MORE_DATA
	cchRmSessionKey      = 32
	rmUniqueProcessBytes = 12
)

// rmProcessInfo mirrors RM_PROCESS_INFO (668 bytes).
type rmProcessInfo struct {
	ProcessID        uint32
	StartLow         uint32
	StartHigh        uint32
	AppName          [256]uint16
	ServiceShortName [64]uint16
	ApplicationType  int32
	AppStatus        uint32
	TSSessionID      uint32
	Restartable      int32
}

// FileHolders lists the pids of the processes that have the file open.
func FileHolders(path string) ([]int, error) {
	var session uint32
	key := make([]uint16, cchRmSessionKey+1)
	if r, _, _ := procRmStartSession.Call(uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&key[0]))); r != 0 {
		return nil, fmt.Errorf("RmStartSession: error %d", r)
	}
	defer procRmEndSession.Call(uintptr(session))
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	if r, _, _ := procRmRegisterRes.Call(uintptr(session), 1, uintptr(unsafe.Pointer(&p)), 0, 0, 0, 0); r != 0 {
		return nil, fmt.Errorf("RmRegisterResources: error %d", r)
	}
	var needed, have, reasons uint32
	var infos []rmProcessInfo
	for try := 0; try < 4; try++ {
		var first *rmProcessInfo
		if len(infos) > 0 {
			first = &infos[0]
		}
		have = uint32(len(infos))
		r, _, _ := procRmGetList.Call(uintptr(session), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&have)),
			uintptr(unsafe.Pointer(first)), uintptr(unsafe.Pointer(&reasons)))
		if r == 0 {
			var pids []int
			for _, in := range infos[:have] {
				pids = append(pids, int(in.ProcessID))
			}
			return pids, nil
		}
		if r != errorMoreData {
			return nil, fmt.Errorf("RmGetList: error %d", r)
		}
		infos = make([]rmProcessInfo, needed+2)
	}
	return nil, fmt.Errorf("RmGetList: the list kept changing")
}

// ImageName is the full path of the program a process runs.
func ImageName(pid int) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	// long paths (up to 32767 characters) need a bigger buffer than MAX_PATH: grow until it fits
	for size := 1024; size <= 65536; size *= 2 {
		buf := make([]uint16, size)
		n := uint32(len(buf))
		err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n)
		if err == nil {
			return windows.UTF16ToString(buf[:n]), nil
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			return "", err
		}
	}
	return "", errors.New("the program path is too long")
}

// shutdownHolders asks every application that has file open to shut down through Restart Manager: it sends
// WM_QUERYENDSESSION / WM_ENDSESSION and the like, so the whole application quits the way it does at logoff, with all
// its windows and its session saved. Without RmForceShutdown it never terminates anything; an application that
// refuses makes the call fail. It blocks until the applications have quit or refused.
func shutdownHolders(file string) error {
	var session uint32
	key := make([]uint16, cchRmSessionKey+1)
	if r, _, _ := procRmStartSession.Call(uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&key[0]))); r != 0 {
		return fmt.Errorf("RmStartSession: error %d", r)
	}
	defer procRmEndSession.Call(uintptr(session))
	p, err := syscall.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	if r, _, _ := procRmRegisterRes.Call(uintptr(session), 1, uintptr(unsafe.Pointer(&p)), 0, 0, 0, 0); r != 0 {
		return fmt.Errorf("RmRegisterResources: error %d", r)
	}
	if r, _, _ := procRmShutdown.Call(uintptr(session), 0, 0); r != 0 {
		return fmt.Errorf("RmShutdown: error %d", r)
	}
	return nil
}
