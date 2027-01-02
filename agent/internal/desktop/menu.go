package desktop

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"foxsync/internal/paths"
	"foxsync/internal/platform"
)

// One foxsync in the menu (DESIGN section 102.2): where a foxsync for the whole computer has its entry, the person's
// own copy takes its own away, and puts it back once that one is gone. A person is never left without one: an entry is
// only taken away when the computer-wide one is there, and only after that has been noted.

// starterMarker notes that this person's entry was taken away (or not made) because of the computer-wide one.
const starterMarker = "menu.starter"

// starterEntry reports whether the computer-wide foxsync and its menu entry are both there (a variable for tests).
var starterEntry = systemStarterEntry

// Menu puts the person's own menu entry in order. optedOut leaves a missing entry missing, unless it was taken away
// here. It returns what it did.
func Menu(env paths.Env, exe string, optedOut bool) ([]string, error) {
	path := ownMenuPath(env)
	if path == "" || platform.Starter(exe) || checkExe(exe) != nil {
		return nil, nil
	}
	marker := filepath.Join(env.DataDir, starterMarker)
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	there := err == nil
	if starterEntry() {
		if !there || !ourMenuEntry(path, exe) {
			return nil, nil
		}
		if err := note(env, marker); err != nil {
			return nil, err // without the note it could not be put back: the entry stays
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
		return []string{"removed " + path + " (foxsync for the whole computer has its own entry)"}, nil
	}
	noted := false
	if _, err := os.Lstat(marker); err == nil {
		noted = true
	}
	var done []string
	if !there {
		if optedOut && !noted {
			return nil, nil
		}
		if platform.FromMSI(exe) { // the Start menu entry is the MSI's
			return nil, nil
		}
		if err := writeMenuEntry(env, exe); err != nil {
			return nil, err // the note stays: tried again next time
		}
		done = []string{path}
	}
	if noted {
		if err := os.Remove(marker); err != nil {
			return done, err
		}
	}
	return done, nil
}

func note(env paths.Env, marker string) error {
	if err := os.MkdirAll(env.DataDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(marker, nil, 0o600)
}
