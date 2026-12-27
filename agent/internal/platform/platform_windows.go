//go:build windows

package platform

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const stillActive = 259 // STILL_ACTIVE, the exit code GetExitCodeProcess reports for a running process

// PidAlive reports whether a process with this pid is running.
func PidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// access denied: it exists but belongs to someone else; invalid parameter: no such pid
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == stillActive
}

var (
	user32          = windows.NewLazySystemDLL("user32.dll")
	procPostMessage = user32.NewProc("PostMessageW")
)

const wmClose = 0x0010

// RequestClose asks the process to close by posting WM_CLOSE to each of its visible top-level windows
// (what clicking the window's close button does; Firefox then shuts down cleanly and saves the session).
// It never terminates the process. An error means the process has no window to ask.
func RequestClose(pid int) error {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumPID, enumHwnds = uint32(pid), nil
	if err := windows.EnumWindows(enumCallback, nil); err != nil {
		return err
	}
	if len(enumHwnds) == 0 {
		return errors.New("the process has no open window to close")
	}
	for _, h := range enumHwnds {
		_, _, _ = procPostMessage.Call(uintptr(h), wmClose, 0, 0)
	}
	return nil
}

// One callback for the whole process: syscall.NewCallback slots are never freed (about 2000 exist), so creating one per
// call would run out. EnumWindows is synchronous, so the target and the result live in package variables under a mutex.
var (
	enumMu       sync.Mutex
	enumPID      uint32
	enumHwnds    []windows.HWND
	enumCallback = syscall.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		var p uint32
		_, _ = windows.GetWindowThreadProcessId(h, &p)
		if p == enumPID && windows.IsWindowVisible(h) {
			enumHwnds = append(enumHwnds, h)
		}
		return 1 // keep enumerating
	})
)

// BrowserWindows counts the visible top-level browser windows (class MozillaWindowClass, the Gecko main window; Firefox
// and Waterfox) of the process pid.
func BrowserWindows(pid int) int {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumPID, enumHwnds = uint32(pid), nil
	if err := windows.EnumWindows(enumCallback, nil); err != nil {
		return 0
	}
	n := 0
	buf := make([]uint16, 64)
	for _, h := range enumHwnds {
		if c, err := windows.GetClassName(h, &buf[0], int32(len(buf))); err == nil && windows.UTF16ToString(buf[:c]) == "MozillaWindowClass" {
			n++
		}
	}
	return n
}

const (
	createNewProcessGroup  = 0x00000200
	detachedProcess        = 0x00000008
	createBreakawayFromJob = 0x01000000
	createNoWindow         = 0x08000000
)

// Detach makes cmd start without a console window and independent of this process.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNewProcessGroup | detachedProcess}
}

// NoWindow makes cmd start without a console window of its own (CREATE_NO_WINDOW). The tray and the background
// daemon have no console (foxsyncw.exe, or HideConsole), so a console program they start, foxsync.exe itself or
// schtasks, would otherwise open a new black window for as long as it runs. Pipes for its output keep working.
func NoWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

// ReExec starts exe again and ends this process (Windows has no exec). It only returns on failure.
func ReExec(exe string, args, env []string) error {
	if len(args) == 0 {
		args = []string{exe}
	}
	start := func(flags uint32) error {
		cmd := exec.Command(exe, args[1:]...)
		cmd.Env = append(append([]string(nil), env...), ReExecParentEnv+"="+strconv.Itoa(os.Getpid()))
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: flags}
		return cmd.Start()
	}
	// Task Scheduler runs a task in a job object that is closed with the task; leave it when the job allows it.
	if err := start(createNewProcessGroup | detachedProcess | createBreakawayFromJob); err != nil {
		if err := start(createNewProcessGroup | detachedProcess); err != nil {
			return err
		}
	}
	os.Exit(0)
	return nil
}

// LockFile takes an exclusive lock on f (LockFileEx). With wait false it returns ErrWouldBlock when held.
func LockFile(f *os.File, wait bool) error {
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK)
	if !wait {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, ol); err != nil {
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
			return ErrWouldBlock
		}
		return err
	}
	return nil
}

// UnlockFile releases a lock taken with LockFile.
func UnlockFile(f *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, new(windows.Overlapped))
}

// FileHeld reports whether another process keeps the file open without sharing. Firefox and Waterfox open
// parent.lock with a share mode of 0 and delete-on-close, so while the browser runs, opening it fails with a
// sharing violation; when it is not running the file is gone or opens normally.
func FileHeld(file string) (bool, error) {
	f, err := os.Open(file)
	if err != nil {
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return true, nil
		}
		return false, err
	}
	_ = f.Close()
	return false, nil
}

// OwnedByMe: Windows file info carries no owner; callers treat files under the user profile as theirs.
func OwnedByMe(os.FileInfo) bool { return true }

// HideConsole closes the console window when this process is the only one attached to it (it was started by Task
// Scheduler or the Run key, not from a terminal), so the background programs leave no window behind.
func HideConsole() {
	pids := make([]uint32, 2)
	n, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&pids[0])), 2)
	if n == 1 {
		_, _, _ = windows.NewLazySystemDLL("kernel32.dll").NewProc("FreeConsole").Call()
	}
}

// IsCrossDevice reports whether err is a move across volumes.
func IsCrossDevice(err error) bool { return errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) }

// RequestCloseFile asks the browser that holds lockFile (its parent.lock) to quit with its whole session saved.
//
// With ONE browser window it posts WM_CLOSE (the window's close button): the browser quits normally, and a page that
// asks before closing (beforeunload, an unsaved form) shows its question; if the user keeps the page, the browser stays
// open and the caller reports that it did not close.
//
// With several windows WM_CLOSE would close them one at a time and lose all but the last from the restored session, so
// Restart Manager's RmShutdown is used (no force flag, so nothing is ever terminated): the browser quits as at logoff,
// which saves every window, but as of a periodic session save (every 15 s; the caller waits one interval first, see
// engine.waitSessionSave). Known limit, seen on Windows 11 with Firefox 162: a page that asks before closing
// cannot show its question in that mode; Firefox hides its windows, hangs about 35 s and exits without its final
// session write (once through its own shutdown crash guard), so the tabs come back from that periodic save.
// If Restart Manager fails at once, the WM_CLOSE fallback is used. RmShutdown blocks until the browser quit, so it
// runs in the background; the caller polls the browser's state as before.
func RequestCloseFile(pid int, lockFile string) error {
	if BrowserWindows(pid) == 1 {
		return RequestClose(pid)
	}
	done := make(chan error, 1)
	go func() { done <- shutdownHolders(lockFile) }()
	select {
	case err := <-done:
		if err == nil {
			return nil
		}
		return RequestClose(pid) // Restart Manager could not do it
	case <-time.After(3 * time.Second):
		return nil // still working: the browser is quitting (or waiting on a prompt); the caller polls
	}
}

// Elevated reports whether this process runs with administrator rights.
func Elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

// StartedAsAdministrator: the person raised this program ("Run as administrator", an administrator's password). Not
// true where the account has one token only (the built-in Administrator, UAC off), which starts everything this way.
func StartedAsAdministrator() bool {
	var kind, n uint32
	const full = 2 // TokenElevationTypeFull
	err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenElevationType, (*byte)(unsafe.Pointer(&kind)), 4, &n)
	return err == nil && kind == full
}
