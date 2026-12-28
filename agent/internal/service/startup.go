package service

// Starting at sign-in on Windows (DESIGN section 120): one ordinary startup entry of the person (the Run key), written
// only after they said yes. Windows shows it in Task Manager and in Settings > Apps > Startup, where it can be switched
// off; foxsync reads that and never changes it.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
)

// Startup is the Windows method of new installs.
const Startup = "startup"

const (
	startupName = "foxsync"
	// legacyStartupName started the tray beside the scheduled task of older installs.
	legacyStartupName = "foxsync tray"
)

// The registry (replaced in tests). Under FOXSYNC_HOME the real one is never touched.
var (
	readStartup   = sysReadStartup   // the command of an entry, and whether Windows has it switched off
	writeStartup  = sysWriteStartup  // writes the command; leaves Windows' switch alone
	deleteStartup = sysDeleteStartup // no error when it is not there
)

// SignIn is how things stand with starting foxsync at sign-in.
type SignIn struct {
	Asked        bool `json:"asked"`          // the person has answered the question
	Want         bool `json:"on"`             // the answer
	Present      bool `json:"present"`        // the startup entry is there
	OffInWindows bool `json:"off_in_windows"` // switched off in Windows' own startup settings
	Task         bool `json:"task"`           // an older install that starts from its scheduled task
}

func choicePath(env paths.Env) string { return filepath.Join(env.DataDir, "signin") }

func signInChoice(env paths.Env) string {
	b, _ := os.ReadFile(choicePath(env))
	return strings.TrimSpace(string(b))
}

// SignInState reads it; it changes nothing.
func SignInState(env paths.Env) SignIn {
	c := signInChoice(env)
	s := SignIn{Asked: c != "", Want: c == "on", Task: fileExists(taskMarkerPath(env))}
	cmd, off, err := readStartup(startupName)
	s.Present, s.OffInWindows = err == nil && cmd != "", err == nil && off
	return s
}

// SetSignIn is the person's answer. An older install's scheduled task is removed, after the new entry is written and read
// back: there is never a moment with nothing, and two starts end in one program (each has its own lock).
func SetSignIn(env paths.Env, exe string, on bool) error {
	if err := fsutil.MkdirPrivate(env.DataDir); err != nil {
		return err
	}
	choice := "off"
	if on {
		if err := checkExe(exe); err != nil {
			return err
		}
		want := `"` + platform.BackgroundExe(exe) + `" tray`
		if err := writeStartup(startupName, want); err != nil {
			return fmt.Errorf("the startup entry could not be written: %w", err)
		}
		if got, _, err := readStartup(startupName); err != nil || got != want {
			return errors.New("the startup entry was not there after writing it; nothing else was changed")
		}
		choice = "on"
	} else if err := deleteStartup(startupName); err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(choicePath(env), []byte(choice+"\n"), 0o600); err != nil {
		return err
	}
	if err := deleteStartup(legacyStartupName); err != nil {
		return err
	}
	return dropTask(env)
}

// dropTask deletes the task of an older install; it stays noted when it is still there afterwards.
func dropTask(env paths.Env) error {
	if !fileExists(taskMarkerPath(env)) {
		return nil
	}
	if realSystem() {
		for _, name := range []string{TaskName(), legacyTaskName} {
			xml, err := queryTask(name)
			if err != nil || !ownTask(xml) {
				continue
			}
			if out, err := schtasks("/Delete", "/TN", name, "/F"); err != nil {
				return fmt.Errorf("the old scheduled task %s could not be removed: %v: %s", name, err, strings.TrimSpace(string(out)))
			}
		}
	}
	return os.Remove(taskMarkerPath(env))
}

// MoveFromTask takes an older install from its scheduled task to the startup entry. Only for something the person asked
// for (Repair): nobody's startup entries are changed without them. A task they switched off stays as it is.
func MoveFromTask(env paths.Env, exe string) (bool, error) {
	if goos != "windows" || !fileExists(taskMarkerPath(env)) || OptOut(env, "service") {
		return false, nil
	}
	if on, off := AutostartState(env, goos, QueryTask); on == "" && strings.Contains(off, "disabled") {
		return false, nil
	}
	return true, SetSignIn(env, exe, true)
}

// removeStartup takes both entries and the answer away (uninstall).
func removeStartup(env paths.Env, dry bool) ([]string, error) {
	var done []string
	for _, name := range []string{startupName, legacyStartupName} {
		if cmd, _, err := readStartup(name); err != nil || cmd == "" {
			continue
		}
		if !dry {
			if err := deleteStartup(name); err != nil {
				return done, err
			}
		}
		done = append(done, "removed the startup entry "+name)
	}
	if !dry {
		if err := os.Remove(choicePath(env)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return done, err
		}
	}
	return done, nil
}

// Unwanted says that nothing has to start foxsync at sign-in on this Windows computer: the person said no, switched it
// off in Windows, or was not asked yet. None of that is a fault, and nothing puts an entry there.
func Unwanted(env paths.Env) bool {
	s := SignInState(env)
	if s.Task {
		return false
	}
	return !s.Want || s.OffInWindows
}
