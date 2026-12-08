//go:build windows

package desktop

import (
	"errors"
	"os"

	"golang.org/x/sys/windows/registry"

	"foxsync/internal/paths"
	"foxsync/internal/platform"
)

// On Windows the tray icon starts at login from the per-user Run key (no administrator needed). The Start Menu
// shortcut is made by the installer script; `foxsync gui` and the tray's "Open foxsync" open the GUI.
const (
	runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue   = "foxsync tray"
)

// runKeyAllowed: under FOXSYNC_HOME (tests, simulated computers) the real registry is never touched.
func runKeyAllowed() bool { return os.Getenv("FOXSYNC_HOME") == "" }

func installLogin(_ paths.Env, exe string, dry bool) ([]string, error) {
	done := []string{`HKCU\` + runKeyPath + `\` + runValue}
	if dry || !runKeyAllowed() {
		return done, nil
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	return done, k.SetStringValue(runValue, `"`+platform.BackgroundExe(exe)+`" tray`)
}

func removeLogin(_ paths.Env, dry bool) ([]string, error) {
	if !loginEntryExists(paths.Env{}) {
		return nil, nil
	}
	done := []string{`HKCU\` + runKeyPath + `\` + runValue}
	if dry || !runKeyAllowed() {
		return done, nil
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	if err := k.DeleteValue(runValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return nil, err
	}
	return done, nil
}

func loginEntryExists(paths.Env) bool {
	if !runKeyAllowed() {
		return true // nothing to put back under FOXSYNC_HOME
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runValue)
	return err == nil
}
