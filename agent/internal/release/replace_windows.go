//go:build windows

package release

import (
	"fmt"
	"os"
)

// replaceExe puts the downloaded file tmpName in place of the program exe and keeps the old one as exe+".prev".
// Windows does not allow overwriting or deleting a running .exe, but it does allow renaming it: the running file is
// renamed aside, the new one takes its name, and the caller restarts the program (the old process keeps running from
// the renamed file until then). A leftover .prev from an earlier update that is still running cannot be removed;
// it is moved to a unique name first so the update still goes through.
//
// NOT YET WIRED: Updater.Apply (update.go) still does the Linux hard link + rename. See DESIGN section 52.
func replaceExe(tmpName, exe string) (prev string, err error) {
	prev = exe + ".prev"
	if err := os.Remove(prev); err != nil && !os.IsNotExist(err) {
		if err := os.Rename(prev, fmt.Sprintf("%s.old-%d", exe, os.Getpid())); err != nil {
			return "", fmt.Errorf("cannot move the previous binary aside: %w", err)
		}
	}
	if err := os.Rename(exe, prev); err != nil {
		return "", fmt.Errorf("cannot keep the previous binary: %w", err)
	}
	if err := os.Rename(tmpName, exe); err != nil {
		_ = os.Rename(prev, exe) // put the old one back
		return "", fmt.Errorf("replace binary: %w", err)
	}
	return prev, nil
}
