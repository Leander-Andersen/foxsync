//go:build windows

package desktop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
)

// The entry in Windows Settings > Apps (per user, no administrator). Its Uninstall opens foxsync's own uninstall page.
const appsKeyPath = `Software\Microsoft\Windows\CurrentVersion\Uninstall\foxsync`

func appsValues(exe string) map[string]string {
	dir, gui := filepath.Dir(exe), platform.BackgroundExe(exe)
	return map[string]string{
		"DisplayName":          "foxsync",
		"DisplayVersion":       Version,
		"Publisher":            "foxsync",
		"DisplayIcon":          filepath.Join(dir, "foxsync.ico"),
		"InstallLocation":      dir,
		"UninstallString":      `"` + gui + `" uninstall --window`,
		"QuietUninstallString": `"` + gui + `" uninstall --yes`,
	}
}

// dropApps takes our own entry away.
func dropApps() error {
	if !runKeyAllowed() {
		return nil
	}
	if err := registry.DeleteKey(registry.CURRENT_USER, appsKeyPath); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// ensureApps writes the entry when it is missing or names another version or folder.
func ensureApps(exe string) error {
	if !runKeyAllowed() {
		return nil
	}
	exe = platform.ConsoleExeFor(exe)
	want := appsValues(exe)
	if k, err := registry.OpenKey(registry.CURRENT_USER, appsKeyPath, registry.QUERY_VALUE); err == nil {
		same := true
		for n, v := range want {
			if have, _, err := k.GetStringValue(n); err != nil || have != v {
				same = false
			}
		}
		k.Close()
		if same {
			return nil
		}
	}
	if png, err := iconFS.ReadFile("icons/foxsync-256.png"); err == nil {
		_ = fsutil.WriteFileAtomic(want["DisplayIcon"], PNGToICO(png), 0o644)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, appsKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	for n, v := range want {
		if err := k.SetStringValue(n, v); err != nil {
			return err
		}
	}
	for _, n := range []string{"NoModify", "NoRepair"} {
		if err := k.SetDWordValue(n, 1); err != nil {
			return err
		}
	}
	return nil
}

// The foxsync:// link of this account (DESIGN section 102.5). It wins over the one an MSI registers for the computer.
const linkKeyPath = `Software\Classes\foxsync`

// registerLink writes the link's entry: always (install-desktop) or only when this account has none.
func registerLink(exe string, always bool) error {
	if !runKeyAllowed() {
		return nil
	}
	if cmd := linkCommand(); !always && cmd != "" && !programGone(cmd) {
		return nil
	}
	gui := platform.BackgroundExe(platform.ConsoleExeFor(exe))
	for _, v := range []struct{ key, name, value string }{
		{linkKeyPath, "", "URL:foxsync"},
		{linkKeyPath, "URL Protocol", ""},
		{linkKeyPath + `\DefaultIcon`, "", filepath.Join(filepath.Dir(gui), "foxsync.ico")},
		{linkKeyPath + `\shell\open\command`, "", LinkCommandFor(gui)},
	} {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, v.key, registry.SET_VALUE)
		if err != nil {
			return err
		}
		err = k.SetStringValue(v.name, v.value)
		k.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// linkCommand is what this account's link entry runs ("" none).
func linkCommand() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, linkKeyPath+`\shell\open\command`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue("")
	return v
}

// removeLink takes the link's entry away when it runs a program in this folder.
func removeLink(dir string, dry bool) (bool, error) {
	if !commandIn(linkCommand(), dir) {
		return false, nil
	}
	if dry {
		return true, nil
	}
	for _, k := range []string{`\shell\open\command`, `\shell\open`, `\shell`, `\DefaultIcon`, ""} {
		if err := registry.DeleteKey(registry.CURRENT_USER, linkKeyPath+k); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return false, err
		}
	}
	return true, nil
}

// RemoveInstall removes what the installer registered besides the login entry: the Apps entry, the Start Menu shortcut
// and the program folder in this user's PATH.
func RemoveInstall(_ paths.Env, exe string, dry bool) ([]string, error) {
	if !runKeyAllowed() {
		return nil, nil
	}
	var done []string
	var errs []error
	if k, err := registry.OpenKey(registry.CURRENT_USER, appsKeyPath, registry.QUERY_VALUE); err == nil {
		k.Close()
		if !dry {
			err = registry.DeleteKey(registry.CURRENT_USER, appsKeyPath)
		}
		if err != nil {
			errs = append(errs, err)
		} else {
			done = append(done, "removed the entry in Windows Settings > Apps")
		}
	}
	if dir, err := windows.KnownFolderPath(windows.FOLDERID_Programs, 0); err == nil {
		lnk := filepath.Join(dir, "foxsync.lnk")
		if _, err := os.Lstat(lnk); err == nil {
			if !dry {
				err = os.Remove(lnk)
			}
			if err != nil {
				errs = append(errs, err)
			} else {
				done = append(done, "removed "+lnk)
			}
		}
	}
	if removed, err := removeLink(filepath.Dir(exe), dry); err != nil {
		errs = append(errs, err)
	} else if removed {
		done = append(done, "removed the foxsync:// link")
	}
	if changed, err := removeFromPath(filepath.Dir(exe), dry); err != nil {
		errs = append(errs, err)
	} else if changed {
		done = append(done, "removed the foxsync folder from your PATH")
	}
	return done, errors.Join(errs...)
}

// AddInstall registers what a person's own install needs besides the login entry and the Apps entry: the program folder
// in this user's PATH and the Start Menu shortcut. Under FOXSYNC_HOME nothing of the real account is touched.
func AddInstall(env paths.Env, exe string) error {
	if !runKeyAllowed() {
		return nil
	}
	var errs []error
	if err := addToPath(filepath.Dir(exe)); err != nil {
		errs = append(errs, fmt.Errorf("PATH: %w", err))
	}
	var err error
	if starterEntry() { // one entry only: the computer's one stays
		_, err = Menu(env, exe, false)
		if err == nil {
			err = note(env, filepath.Join(env.DataDir, starterMarker))
		}
	} else {
		if err = writeMenuEntry(env, exe); err == nil {
			_ = os.Remove(filepath.Join(env.DataDir, starterMarker))
		}
	}
	if err != nil {
		errs = append(errs, fmt.Errorf("Start menu: %w", err))
	}
	return errors.Join(errs...)
}

// addToPath appends dir to this user's PATH, keeping the value's type (an expandable string stays one).
func addToPath(dir string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	cur, typ, err := k.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		cur, typ, err = "", registry.EXPAND_SZ, nil
	}
	if err != nil {
		return err
	}
	next := withDir(cur, dir, expandEnv)
	if next == cur {
		return nil
	}
	if err := setPath(k, typ, next); err != nil {
		return err
	}
	tellEnvironment()
	return nil
}

func expandEnv(s string) string {
	if e, err := registry.ExpandString(s); err == nil {
		return e
	}
	return s
}

func setPath(k registry.Key, typ uint32, v string) error {
	if typ == registry.EXPAND_SZ {
		return k.SetExpandStringValue("Path", v)
	}
	return k.SetStringValue("Path", v)
}

// removeFromPath takes dir out of this user's PATH; the other parts and the value's type stay exactly as they are.
func removeFromPath(dir string, dry bool) (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer k.Close()
	cur, typ, err := k.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	next := withoutDir(cur, dir, expandEnv)
	if next == cur || dry {
		return next != cur, nil
	}
	if err = setPath(k, typ, next); err == nil {
		tellEnvironment()
	}
	return true, err
}

// tellEnvironment lets running programs (Explorer) know that the PATH changed.
func tellEnvironment() {
	name, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	const broadcast, settingChange, abortIfHung = 0xffff, 0x1a, 2
	_, _, _ = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW").
		Call(broadcast, settingChange, 0, uintptr(unsafe.Pointer(name)), abortIfHung, 5000, 0)
}
