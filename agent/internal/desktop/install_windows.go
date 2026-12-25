//go:build windows

package desktop

import (
	"errors"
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
	if changed, err := removeFromPath(filepath.Dir(exe), dry); err != nil {
		errs = append(errs, err)
	} else if changed {
		done = append(done, "removed the foxsync folder from your PATH")
	}
	return done, errors.Join(errs...)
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
	next := withoutDir(cur, dir, func(s string) string {
		if e, err := registry.ExpandString(s); err == nil {
			return e
		}
		return s
	})
	if next == cur || dry {
		return next != cur, nil
	}
	if typ == registry.EXPAND_SZ {
		err = k.SetExpandStringValue("Path", next)
	} else {
		err = k.SetStringValue("Path", next)
	}
	if err == nil {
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
