//go:build !windows

package platform

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// PidAlive reports whether a process with this pid exists (a process of another user counts as alive).
func PidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// RequestClose asks the process to shut down cleanly (SIGTERM). It never kills.
func RequestClose(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

// Detach makes cmd start in its own session, so it outlives this process and its terminal.
func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// NoWindow: only Windows opens console windows for child programs.
func NoWindow(*exec.Cmd) {}

// ReExec replaces the running process image with exe. It only returns on failure.
func ReExec(exe string, args, env []string) error { return syscall.Exec(exe, args, env) }

// LockFile takes an exclusive advisory lock on f. With wait false it returns ErrWouldBlock when the lock is held.
func LockFile(f *os.File, wait bool) error {
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return ErrWouldBlock
		}
		return err
	}
	return nil
}

// UnlockFile releases a lock taken with LockFile.
func UnlockFile(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }

// FileHeld probes whether another process holds a POSIX write lock on the file (a browser's .parentlock).
func FileHeld(file string) (bool, error) {
	f, err := os.Open(file)
	if err != nil {
		return false, err
	}
	defer f.Close()
	fl := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: 0, Start: 0, Len: 0}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &fl); err != nil {
		return false, err
	}
	return fl.Type != syscall.F_UNLCK, nil
}

// OwnedByMe reports whether the file belongs to the current user (unknown owners count as not mine).
func OwnedByMe(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

// HideConsole does nothing on this system.
func HideConsole() {}

// IsCrossDevice reports whether err is a rename across file systems.
func IsCrossDevice(err error) bool { return errors.Is(err, syscall.EXDEV) }

// BrowserWindows is only needed on Windows (the close method depends on it there).
func BrowserWindows(int) int { return 0 }

// RequestCloseFile asks the browser to quit; on Linux that is SIGTERM to its pid (lockFile is not needed).
func RequestCloseFile(pid int, _ string) error { return RequestClose(pid) }

// Elevated reports whether this process runs as root.
func Elevated() bool { return os.Geteuid() == 0 }

// StartedAsAdministrator is about Windows only.
func StartedAsAdministrator() bool { return false }
