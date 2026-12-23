//go:build windows

package platform

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// KillOwn ends process pid at once, but only when it is this user's and its program is exe (its window-less twin, or a
// renamed older copy of one of them, see sameProgram). It never goes by name alone.
func KillOwn(pid int, exe string) error {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(h) // the handle keeps the pid from being reused between the checks and the end
	var token windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token); err != nil {
		return fmt.Errorf("process %d: %w", pid, err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return fmt.Errorf("process %d: %w", pid, err)
	}
	if user.User.Sid.String() != CurrentUserSID() {
		return fmt.Errorf("process %d belongs to another user", pid)
	}
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return fmt.Errorf("process %d: %w", pid, err)
	}
	if image := windows.UTF16ToString(buf[:n]); !sameProgram(image, exe) {
		return fmt.Errorf("process %d runs another program (%s)", pid, image)
	}
	return windows.TerminateProcess(h, 1)
}
