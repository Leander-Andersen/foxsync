//go:build !windows

package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// browserPID is the process holding the profile's lock, after checking it is a local process that has files of this
// profile folder open (so a recycled pid or a lock of another computer is never signalled).
func browserPID(dir string) (int, error) {
	target, err := os.Readlink(filepath.Join(dir, "lock"))
	if err != nil {
		return 0, errors.New("the browser's lock does not name a process; close the browser yourself")
	}
	i := strings.LastIndexByte(target, '+')
	pid, perr := strconv.Atoi(target[i+1:])
	if i < 0 || perr != nil || pid <= 1 {
		return 0, errors.New("the browser's lock does not name a process; close the browser yourself")
	}
	clean := filepath.Clean(dir) + string(filepath.Separator)
	fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		return 0, fmt.Errorf("process %d of the lock cannot be checked (%v); close the browser yourself", pid, err)
	}
	for _, f := range fds {
		if t, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, f.Name())); err == nil && strings.HasPrefix(t, clean) {
			return pid, nil
		}
	}
	return 0, fmt.Errorf("process %d does not have this profile open; close the browser yourself", pid)
}
