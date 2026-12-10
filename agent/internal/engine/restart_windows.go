//go:build windows

package engine

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"foxsync/internal/platform"
)

// browserPID is the process that holds the profile's parent.lock open (Restart Manager), after checking that it is
// a Firefox-family program. Windows has no lock symlink with a pid; the lock file is held by the main browser
// process, so a recycled pid or an unrelated program is never asked to close.
func browserPID(dir string) (int, error) {
	pids, err := platform.FileHolders(filepath.Join(dir, "parent.lock"))
	if err != nil {
		return 0, fmt.Errorf("could not tell which process runs this profile (%v); close the browser yourself", err)
	}
	for _, pid := range pids {
		img, err := platform.ImageName(pid)
		if err != nil {
			continue
		}
		base := strings.ToLower(filepath.Base(img))
		if strings.Contains(base, "firefox") || strings.Contains(base, "waterfox") {
			return pid, nil
		}
	}
	return 0, errors.New("no browser process holds this profile; close the browser yourself")
}
