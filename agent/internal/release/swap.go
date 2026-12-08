package release

import (
	"fmt"
	"os"
	"time"
)

// Putting a new program file in place. Linux: keep the old file as <exe>.prev with a hard link (same inode, so the
// running process is unaffected) and rename the new file over exe. Windows cannot overwrite or delete a running .exe
// but can rename it, so the running file itself is renamed to <exe>.prev and the new file takes its name. Both shapes
// live here, OS-neutral, so both are tested on Linux; swap_unix.go and swap_windows.go only choose one.

// swapByLink is the Linux way. beforeSwap runs after the old binary is kept and before the new one is in place.
func swapByLink(tmpName, exe string, beforeSwap func()) (prev string, err error) {
	prev = exe + ".prev"
	_ = os.Remove(prev)
	if err := os.Link(exe, prev); err != nil {
		if cerr := copyFile(exe, prev); cerr != nil {
			return "", fmt.Errorf("cannot keep the previous binary: %w", cerr)
		}
	}
	beforeSwap()
	if err := os.Rename(tmpName, exe); err != nil {
		return "", fmt.Errorf("replace binary: %w", err)
	}
	return prev, nil
}

// moveAside renames name to a unique ".old-<ns>" next to it, for files that cannot be deleted while running.
func moveAside(name string) error {
	return os.Rename(name, fmt.Sprintf("%s.old-%d", name, time.Now().UnixNano()))
}

// swapByRename is the Windows way. A leftover .prev (from an earlier update, maybe still running) is removed, or moved
// aside when it cannot be removed, so the update still goes through. A failed second rename puts the old file back.
func swapByRename(tmpName, exe string, beforeSwap func()) (prev string, err error) {
	prev = exe + ".prev"
	if err := os.Remove(prev); err != nil && !os.IsNotExist(err) {
		if err := moveAside(prev); err != nil {
			return "", fmt.Errorf("cannot move the previous binary aside: %w", err)
		}
	}
	if err := os.Rename(exe, prev); err != nil {
		return "", fmt.Errorf("cannot keep the previous binary: %w", err)
	}
	beforeSwap()
	if err := os.Rename(tmpName, exe); err != nil {
		_ = os.Rename(prev, exe) // put the old one back
		return "", fmt.Errorf("replace binary: %w", err)
	}
	return prev, nil
}

// restoreByRename puts prev back as exe when exe may be running: the current file goes aside first.
func restoreByRename(prev, exe string) error {
	if _, err := os.Lstat(exe); err == nil {
		if err := moveAside(exe); err != nil {
			return err
		}
	}
	if err := os.Rename(prev, exe); err != nil {
		return err
	}
	return nil
}
