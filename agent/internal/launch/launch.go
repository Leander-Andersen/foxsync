// Package launch finds a browser binary and starts it on a profile directory.
package launch

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ErrNoBrowser is wrapped by Find when the browser is not installed.
var ErrNoBrowser = errors.New("browser not installed")

// Browser is a resolved way to start a browser family.
type Browser struct {
	Argv []string // command and fixed arguments
	Kind string   // native | flatpak | snap | custom
}

var names = map[string][]string{
	"firefox":  {"firefox", "firefox-esr"},
	"waterfox": {"waterfox", "waterfox-g", "waterfox-classic"},
	"chromium": {"chromium", "chromium-browser"},
	"chrome":   {"google-chrome", "google-chrome-stable"},
	"brave":    {"brave-browser", "brave", "brave-browser-stable"},
	"vivaldi":  {"vivaldi", "vivaldi-stable"},
	"edge":     {"microsoft-edge", "microsoft-edge-stable"},
	"opera":    {"opera", "opera-stable"},
	"operagx":  {"opera-gx", "opera-gx-stable"},
}

var flatpakIDs = map[string]string{
	"firefox":  "org.mozilla.firefox",
	"waterfox": "net.waterfox.waterfox",
	"chromium": "org.chromium.Chromium",
	"chrome":   "com.google.Chrome",
	"brave":    "com.brave.Browser",
	"vivaldi":  "com.vivaldi.Vivaldi",
	"edge":     "com.microsoft.Edge",
	"opera":    "com.opera.Opera",
	"operagx":  "com.opera.opera-gx",
}

// snapCommands: what Snap puts in /snap/bin, which the PATH of a user service may not have.
var snapCommands = map[string]string{
	"firefox": "firefox", "chromium": "chromium", "brave": "brave", "vivaldi": "vivaldi.vivaldi-stable", "opera": "opera", "operagx": "opera-gx",
}

func snapCommand(family string) string {
	if c := snapCommands[family]; c != "" {
		if _, err := os.Stat("/snap/bin/" + c); err == nil {
			return "/snap/bin/" + c
		}
	}
	return ""
}

// Find resolves the command for a family: $FOXSYNC_FIREFOX / $FOXSYNC_WATERFOX (a command line),
// then the configured command, then the PATH, /snap/bin and Flatpak.
func Find(family string, configured map[string][]string) (*Browser, error) {
	if _, ok := names[family]; !ok {
		return nil, fmt.Errorf("unknown browser family %q", family)
	}
	if v := strings.Fields(os.Getenv("FOXSYNC_" + strings.ToUpper(family))); len(v) > 0 {
		return &Browser{Argv: v, Kind: "custom"}, nil
	}
	if v := configured[family]; len(v) > 0 {
		return &Browser{Argv: v, Kind: "custom"}, nil
	}
	for _, n := range names[family] {
		if p, err := exec.LookPath(n); err == nil {
			return &Browser{Argv: []string{p}, Kind: "native"}, nil
		}
	}
	if p := findPlatform(family); p != "" {
		return &Browser{Argv: []string{p}, Kind: "native"}, nil
	}
	if p := snapCommand(family); p != "" {
		return &Browser{Argv: []string{p}, Kind: "snap"}, nil
	}
	if fp, err := exec.LookPath("flatpak"); err == nil {
		if exec.Command(fp, "info", flatpakIDs[family]).Run() == nil {
			return &Browser{Argv: []string{fp, "run", flatpakIDs[family]}, Kind: "flatpak"}, nil
		}
	}
	return nil, fmt.Errorf("no %s browser found; install it, or set FOXSYNC_%s to its command: %w", family, strings.ToUpper(family), ErrNoBrowser)
}

// Installed says whether Find would find the browser, without running any program: `flatpak info` creates folders in the
// user's home, so Flatpak apps are looked for in their folders (appDirs: the "app" folders of the installations).
func Installed(family string, configured map[string][]string, appDirs []string) bool {
	if _, ok := names[family]; !ok {
		return false
	}
	if len(strings.Fields(os.Getenv("FOXSYNC_"+strings.ToUpper(family)))) > 0 || len(configured[family]) > 0 {
		return true
	}
	for _, n := range names[family] {
		if _, err := exec.LookPath(n); err == nil {
			return true
		}
	}
	if findPlatform(family) != "" {
		return true
	}
	if snapCommand(family) != "" {
		return true
	}
	for _, d := range appDirs {
		if fi, err := os.Stat(filepath.Join(d, flatpakIDs[family])); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

// Command builds the exec.Cmd that opens a profile. Native/custom launches use -profile <dir>
// (-no-remote so the browser never hands the request to an instance running another profile);
// sandboxed ones (flatpak, snap) cannot see arbitrary host paths, so they select the profile by
// its name in profiles.ini with -P. extra are appended (e.g. --headless in tests).
func (b *Browser) Command(profileDir, profileName string, extra []string) *exec.Cmd {
	args := append([]string(nil), b.Argv[1:]...)
	if isChromiumDir(profileDir) {
		// Chromium family: the user-data directory and the profile folder inside it
		args = append(args, "--user-data-dir="+filepath.Dir(profileDir), "--profile-directory="+filepath.Base(profileDir))
		args = append(args, extra...)
		return exec.Command(b.Argv[0], args...)
	}
	switch b.Kind {
	case "flatpak", "snap":
		args = append(args, "-no-remote", "-P", profileName)
	default:
		args = append(args, "-no-remote", "-profile", profileDir)
	}
	args = append(args, extra...)
	return exec.Command(b.Argv[0], args...)
}

// isChromiumDir: a profile folder named like Chromium's (Default, Profile N) inside a directory with a Local State.
func isChromiumDir(dir string) bool {
	b := filepath.Base(dir)
	if b != "Default" && !(strings.HasPrefix(b, "Profile ") && len(b) > 8) {
		return false
	}
	_, err := os.Stat(filepath.Join(filepath.Dir(dir), "Local State"))
	return err == nil
}

// Start launches the browser detached from this process.
func (b *Browser) Start(profileDir, profileName string, extra []string) (*exec.Cmd, error) {
	c := b.Command(profileDir, profileName, extra)
	c.Stdin, c.Stdout, c.Stderr = nil, nil, nil
	if err := c.Start(); err != nil {
		return nil, err
	}
	go func() { _ = c.Wait() }()
	return c, nil
}

var ErrNotFound = errors.New("browser not found")
