//go:build !windows

package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// KillOwn ends process pid at once, but only when it is this user's and its program is exe (or a renamed older copy of
// it, see sameProgram). It never goes by name alone.
func KillOwn(pid int, exe string) error {
	dir := fmt.Sprintf("/proc/%d", pid)
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("process %d belongs to another user", pid)
	}
	image, err := os.Readlink(filepath.Join(dir, "exe"))
	if err != nil {
		return err
	}
	image = strings.TrimSuffix(image, " (deleted)")
	if !sameProgram(image, exe) {
		return fmt.Errorf("process %d runs another program (%s)", pid, image)
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}
