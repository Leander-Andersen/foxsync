// Package desktop installs the freedesktop integration of foxsync, all per user and without root:
// an application-menu entry ("foxsync", opens the local GUI), its icons in the hicolor theme and an
// XDG autostart entry that starts the tray icon at login. Remove deletes exactly those files.
package desktop

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
)

// Version is the running program's version, shown in Windows Settings > Apps (set by main).
var Version string

//go:embed icons/*.png icons/foxsync.svg
var iconFS embed.FS

// TrayIcon returns the PNG of a tray state: ok | syncing | attention | paused | setup.
func TrayIcon(kind string) []byte {
	b, err := iconFS.ReadFile("icons/tray-" + kind + ".png")
	if err != nil {
		b, _ = iconFS.ReadFile("icons/tray-attention.png")
	}
	if runtime.GOOS == "windows" {
		return PNGToICO(b) // the Windows tray only takes .ico
	}
	return b
}

// AppIcon is foxsync's own icon as a PNG.
func AppIcon() []byte {
	b, _ := iconFS.ReadFile("icons/foxsync-48.png")
	return b
}

// dataHome is the XDG data home (the parent of foxsync's own data dir).
func dataHome(env paths.Env) string { return filepath.Dir(env.DataDir) }

func appEntryPath(env paths.Env) string {
	return filepath.Join(dataHome(env), "applications", "foxsync.desktop")
}
func trayAutostartPath(env paths.Env) string {
	return filepath.Join(env.XDGConfig, "autostart", "foxsync-tray.desktop")
}

type iconFile struct{ src, dst string }

func iconFiles(env paths.Env) []iconFile {
	h := filepath.Join(dataHome(env), "icons", "hicolor")
	return []iconFile{
		{"icons/foxsync-48.png", filepath.Join(h, "48x48", "apps", "foxsync.png")},
		{"icons/foxsync-128.png", filepath.Join(h, "128x128", "apps", "foxsync.png")},
		{"icons/foxsync-256.png", filepath.Join(h, "256x256", "apps", "foxsync.png")},
		{"icons/foxsync.svg", filepath.Join(h, "scalable", "apps", "foxsync.svg")},
	}
}

// execQuote quotes a path for the Exec key (desktop entry spec: double quotes, backslash-escape the
// reserved characters, and double the backslashes once more for the key's own string escaping).
func execQuote(exe string) string {
	return `"` + strings.NewReplacer(`\`, `\\\\`, `"`, `\"`, "`", "\\`", "$", `\$`, "%", "%%").Replace(exe) + `"`
}

// AppEntryText is the application-menu entry.
func AppEntryText(exe string) string {
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Version=1.0
Name=foxsync
GenericName=Browser profile sync
Comment=Sync your Firefox and Waterfox profiles between computers
Exec=%s gui
Icon=foxsync
Terminal=false
Categories=Network;
Keywords=firefox;waterfox;sync;profile;
StartupNotify=false
`, execQuote(exe))
}

// TrayAutostartText starts the tray at login. X-KDE-autostart-after makes Plasma start it after the
// panel, so the StatusNotifierWatcher exists (the tray also waits for it for a while).
func TrayAutostartText(exe string) string {
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=foxsync tray
Comment=foxsync status icon
Exec=%s tray
Icon=foxsync
Terminal=false
NoDisplay=true
X-KDE-autostart-after=panel
X-GNOME-Autostart-enabled=true
`, execQuote(exe))
}

func checkExe(exe string) error {
	if !filepath.IsAbs(exe) || strings.ContainsAny(exe, "\n\r\x00") {
		return fmt.Errorf("unsuitable executable path %q", exe)
	}
	return nil
}

// Install writes the entries and icons (atomically, idempotent). It returns what it wrote.
func Install(env paths.Env, exe string, dry bool) ([]string, error) {
	if err := checkExe(exe); err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		done, err := installLogin(env, exe, dry)
		if err == nil && !dry {
			err = ensureApps(exe)
		}
		return done, err
	}
	var done []string
	write := func(p string, data []byte) error {
		done = append(done, p)
		if dry {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return fsutil.WriteFileAtomic(p, data, 0o644)
	}
	for _, f := range iconFiles(env) {
		b, err := iconFS.ReadFile(f.src)
		if err != nil {
			return done, err
		}
		if err := write(f.dst, b); err != nil {
			return done, err
		}
	}
	if err := write(appEntryPath(env), []byte(AppEntryText(exe))); err != nil {
		return done, err
	}
	if err := write(trayAutostartPath(env), []byte(TrayAutostartText(exe))); err != nil {
		return done, err
	}
	return done, nil
}

// Ensure writes the application-menu entry, its icons and the tray autostart entry when the menu entry is
// missing (the installer could not write them, or something removed them). optedOut (the owner ran
// `foxsync uninstall-desktop` / `uninstall-service`) makes it do nothing. It never rewrites an entry that exists,
// so a hand-edited one survives. Returns what it wrote.
func Ensure(env paths.Env, exe string, optedOut bool) ([]string, error) {
	if optedOut {
		return nil, nil
	}
	if runtime.GOOS == "windows" {
		if err := ensureApps(exe); err != nil { // an update changes the version shown there
			return nil, err
		}
		if loginEntryExists(env) {
			return nil, nil
		}
		return Install(env, exe, false)
	}
	if _, err := os.Lstat(appEntryPath(env)); err == nil {
		return nil, nil
	}
	return Install(env, exe, false)
}

// Remove deletes every file Install wrote (and only those). It returns what it removed.
func Remove(env paths.Env, dry bool) ([]string, error) {
	if runtime.GOOS == "windows" {
		return removeLogin(env, dry)
	}
	var done []string
	targets := []string{appEntryPath(env), trayAutostartPath(env)}
	for _, f := range iconFiles(env) {
		targets = append(targets, f.dst)
	}
	for _, p := range targets {
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		if !dry {
			if err := os.Remove(p); err != nil {
				return done, err
			}
		}
		done = append(done, "removed "+p)
	}
	return done, nil
}
