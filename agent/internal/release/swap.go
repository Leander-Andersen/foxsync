package release

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Putting a new program file in place. Linux: keep the old file as <exe>.prev with a hard link (same inode, so the
// running process is unaffected) and rename the new file over exe. Windows cannot overwrite or delete a running .exe
// but can rename it, so the running file itself is renamed to <exe>.prev and the new file takes its name. Both shapes
// live here, OS-neutral, so both are tested on Linux; swap_unix.go and swap_windows.go only choose one.

// swapByLink is the Linux way. beforeSwap runs after the old binary is kept and before the new one is in place.
func swapByLink(tmpName, exe string, beforeSwap func()) (prev string, err error) {
	if missing(exe) {
		return installFresh(tmpName, exe, beforeSwap)
	}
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
	if missing(exe) {
		return installFresh(tmpName, exe, beforeSwap)
	}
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

func missing(name string) bool {
	_, err := os.Lstat(name)
	return os.IsNotExist(err)
}

// installFresh puts the new file in place when there is no old one (a Windows pair whose second program was never
// installed, a hand-copied foxsync.exe): nothing to keep, so no .prev, and prev is returned empty.
func installFresh(tmpName, exe string, beforeSwap func()) (string, error) {
	beforeSwap()
	if err := os.Rename(tmpName, exe); err != nil {
		return "", fmt.Errorf("replace binary: %w", err)
	}
	return "", nil
}

// undoSwap reverses a swap: prev is what swapIn returned. An empty prev means the file did not exist before, so it
// is taken away again (moved aside when it cannot be deleted because it runs).
func undoSwap(prev, exe string, restore func(prev, exe string) error) error {
	if prev == "" {
		if err := os.Remove(exe); err != nil && !os.IsNotExist(err) {
			return moveAside(exe)
		}
		return nil
	}
	return restore(prev, exe)
}

// cleanOld removes the ".old-<ns>" files that moveAside leaves for programs that were running at the time (best effort:
// one that still runs cannot be deleted and is tried again at the next update).
func cleanOld(dir string) {
	for _, pat := range []string{"foxsync.exe.old-*", "foxsyncw.exe.old-*"} {
		old, _ := filepath.Glob(filepath.Join(dir, pat))
		for _, o := range old {
			_ = os.Remove(o)
		}
	}
}

// The pair marker (foxsync.pair next to the programs) says which version both Windows programs were last installed as
// together: the version after a complete update, "updating" while one is in progress (so a crash leaves it behind), and
// "rolled back" after a rollback. A missing marker (a fresh install) is fine; a marker that is not the target version
// makes Apply reinstall both files from the manifest.
const pairMarkerName = PairMarker

// PairMarker is that file's name, for the uninstall.
const PairMarker = "foxsync.pair"

func writePairMarker(dir, v string) {
	_ = os.WriteFile(filepath.Join(dir, pairMarkerName), []byte(v+"\n"), 0o644)
}

func pairMarkerDiffers(dir, version string) bool {
	b, err := os.ReadFile(filepath.Join(dir, pairMarkerName))
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(b)) != version
}

func pairMarkerIs(dir, v string) bool {
	b, err := os.ReadFile(filepath.Join(dir, pairMarkerName))
	return err == nil && strings.TrimSpace(string(b)) == v
}
