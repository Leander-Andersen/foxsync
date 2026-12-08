//go:build windows

package notify

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// Send shows a toast notification and returns 0 (Windows toasts have no id here). It runs a short PowerShell
// script through the WinRT ToastNotificationManager, using PowerShell's own application id so no shortcut or
// registration is needed. The text goes in through the environment, never into the script, so it needs no quoting.
// timeout is ignored: Windows decides how long a toast stays.
func Send(ctx context.Context, summary, body string, _ time.Duration) (uint32, error) {
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", toastScript())
	cmd.Env = append(os.Environ(), "FOXSYNC_TOAST_TITLE="+summary, "FOXSYNC_TOAST_BODY="+body)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	if out, err := cmd.CombinedOutput(); err != nil {
		return 0, &sendError{err, string(out)}
	}
	return 0, nil
}

type sendError struct {
	err error
	out string
}

func (e *sendError) Error() string { return "toast: " + e.err.Error() + ": " + e.out }
