// Package desktop installs the freedesktop integration of foxsync, all per user and without root:
// an application-menu entry ("foxsync", opens the local GUI), its icons in the hicolor theme and an
// XDG autostart entry that starts the tray icon at login. Remove deletes exactly those files.
package desktop

import (
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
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

// AppIconLarge is the same at 256 pixels: what the Windows programs carry (cmd/foxsync/gen).
func AppIconLarge() []byte {
	b, _ := iconFS.ReadFile("icons/foxsync-256.png")
	return b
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

// The foxsync:// link (DESIGN section 102.5) is an entry of its own, not shown in the menu: it takes exactly the link.
const (
	linkEntry = "foxsync-link.desktop"
	linkType  = "x-scheme-handler/foxsync"
)

func linkEntryPath(env paths.Env) string {
	return filepath.Join(dataHome(env), "applications", linkEntry)
}

// LinkEntryText is the entry that opens foxsync:// links.
func LinkEntryText(exe string) string {
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Version=1.0
Name=foxsync
Exec=%s link %%u
Icon=foxsync
Terminal=false
NoDisplay=true
MimeType=%s;
`, execQuote(exe), linkType)
}

// NotePrefix starts a line of Install, Ensure and Remove that is not a file but something that could not be done.
const NotePrefix = "note: "

func linkDefaultNote(env paths.Env, on bool) []string {
	if err := setLinkDefault(env, on); err != nil {
		return []string{NotePrefix + "the list of programs for foxsync:// links (mimeapps.list) was not changed: " + err.Error()}
	}
	return nil
}

// setLinkDefault makes our entry the program for the link type, unless the person's list names one already (on), or takes
// out the line that names ours (off). Everything else in the file stays as it is.
func setLinkDefault(env paths.Env, on bool) error {
	p := filepath.Join(env.XDGConfig, "mimeapps.list")
	// a link to the person's own file stays a link: its target is written
	for range 8 {
		to, err := os.Readlink(p)
		if err != nil {
			break
		}
		if !filepath.IsAbs(to) {
			to = filepath.Join(filepath.Dir(p), to)
		}
		p = to
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(p); err == nil {
		mode = fi.Mode().Perm()
	}
	b, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	next := withLinkDefault(string(b), on)
	if next == string(b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(p, []byte(next), mode)
}

func withLinkDefault(list string, on bool) string {
	const section, ours = "[Default Applications]", linkType + "=" + linkEntry
	lines := strings.Split(list, "\n")
	at, in := -1, false
	for i := 0; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		if strings.HasPrefix(l, "[") {
			if in = l == section; in {
				at = i
			}
			continue
		}
		if !in {
			continue
		}
		key, val, ok := strings.Cut(l, "=") // spaces around "=" are allowed
		if !ok || strings.TrimSpace(key) != linkType {
			continue
		}
		if !on && strings.TrimSuffix(strings.TrimSpace(val), ";") == linkEntry {
			return strings.Join(append(lines[:i:i], lines[i+1:]...), "\n")
		}
		if on {
			return list
		}
	}
	switch {
	case !on:
		return list
	case at >= 0:
		return strings.Join(append(lines[:at+1:at+1], append([]string{ours}, lines[at+1:]...)...), "\n")
	}
	if list != "" && !strings.HasSuffix(list, "\n") {
		list += "\n"
	}
	return list + section + "\n" + ours + "\n"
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
			err = errors.Join(listInApps(exe), registerLink(exe, true))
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
	if err := write(linkEntryPath(env), []byte(LinkEntryText(exe))); err != nil {
		return done, err
	}
	marker := filepath.Join(env.DataDir, starterMarker)
	switch {
	case !starterEntry():
		if err := write(appEntryPath(env), []byte(AppEntryText(exe))); err != nil {
			return done, err
		}
		if !dry {
			_ = os.Remove(marker)
		}
	case !dry: // the computer's entry is there (Menu): noted, so that ours comes when that one goes
		if err := note(env, marker); err != nil {
			return done, err
		}
	}
	if err := write(trayAutostartPath(env), []byte(TrayAutostartText(exe))); err != nil {
		return done, err
	}
	if !dry { // last, and never a reason to stop: the person's own list of programs
		done = append(done, linkDefaultNote(env, true)...)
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
		// an update changes the version shown there, and the first one that knows the link registers it
		if err := errors.Join(listInApps(exe), registerLink(exe, false)); err != nil {
			return nil, err
		}
		// the start at sign-in is the person's answer (service.SetSignIn): nothing puts an entry here by itself
		return nil, nil
	}
	_, appErr := os.Lstat(appEntryPath(env))
	if _, err := os.Lstat(linkEntryPath(env)); err == nil && (appErr == nil || starterEntry()) {
		return nil, nil
	}
	if appErr == nil {
		// installed by a version that did not know the link: only that is added, a hand-edited menu entry stays
		if err := checkExe(exe); err != nil {
			return nil, err
		}
		if err := fsutil.WriteFileAtomic(linkEntryPath(env), []byte(LinkEntryText(exe)), 0o644); err != nil {
			return nil, err
		}
		return append([]string{linkEntryPath(env)}, linkDefaultNote(env, true)...), nil
	}
	return Install(env, exe, false)
}

// Remove deletes every file Install wrote (and only those). It returns what it removed.
func Remove(env paths.Env, dry bool) ([]string, error) {
	if runtime.GOOS == "windows" {
		done, err := removeLogin(env, dry)
		if removed, lerr := removeLink(env.DataDir, dry); lerr != nil {
			err = errors.Join(err, lerr)
		} else if removed {
			done = append(done, "removed the foxsync:// link")
		}
		return done, err
	}
	var done []string
	targets := []string{appEntryPath(env), trayAutostartPath(env), linkEntryPath(env)}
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
	if !dry {
		done = append(done, linkDefaultNote(env, false)...)
	}
	return done, nil
}

// listInApps: a copy that the MSI installed is in Settings > Apps already, as the MSI's own entry. There is one entry: the
// one an earlier install by script or setup program wrote is taken away.
func listInApps(exe string) error {
	if platform.FromMSI(exe) {
		return dropApps()
	}
	return ensureApps(exe)
}
