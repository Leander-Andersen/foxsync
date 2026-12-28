// Package discover finds local Firefox / Waterfox profiles (DESIGN section 6.2).
package discover

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"foxsync/internal/ini"
)

const (
	Firefox  = "firefox"
	Waterfox = "waterfox"
)

// Root is a directory that may contain profiles.ini / installs.ini.
type Root struct {
	Path   string `json:"path"`
	Family string `json:"family"`
}

type Profile struct {
	Family          string `json:"family"`
	Root            string `json:"root"`
	Path            string `json:"path"` // absolute profile directory
	Name            string `json:"name"`
	Group           string `json:"group,omitempty"` // profile group (selectable profiles) store id, e.g. "8df0e124"
	Default         bool   `json:"default"`
	Exists          bool   `json:"exists"`
	Empty           bool   `json:"empty,omitempty"`             // never used: no prefs.js / places.sqlite (e.g. Waterfox's legacy *.68-edition-default)
	LastVersion     string `json:"last_version,omitempty"`      // compatibility.ini
	LastPlatformDir string `json:"last_platform_dir,omitempty"` // compatibility.ini
	Unregistered    bool   `json:"unregistered,omitempty"`      // a profile-looking folder in the root that neither profiles.ini nor a group store lists
	NotInSwitcher   bool   `json:"not_in_switcher,omitempty"`   // listed in profiles.ini only, while the root has a Profile Groups store without a row for it: Firefox's profile switcher does not show it
	order           int    // row id inside the group store (sorting only)
}

// DefaultRoots lists the well-known roots relative to home, plus extras from config.
func DefaultRoots(home string, extra []Root) []Root {
	roots := rootsFor(runtime.GOOS, home, appDataDir(home))
	for _, e := range extra {
		if e.Path != "" && (e.Family == Firefox || e.Family == Waterfox) {
			roots = append(roots, Root{filepath.Clean(e.Path), e.Family})
		}
	}
	return roots
}

// NewProfileRoots is DefaultRoots for adding a profile. Firefox keeps using <base>/.mozilla/firefox while that
// folder exists and reads <base>/[.]config/mozilla/firefox only without it, so the second one of such a pair is left
// out then; a folder reached twice (a link) is listed once.
func NewProfileRoots(home string, extra []Root) []Root {
	var out []Root
	seen := map[string]bool{}
	for _, r := range DefaultRoots(home, extra) {
		if unreadXDGRoot(home, r.Path) || seen[resolved(r.Path)] {
			continue
		}
		seen[resolved(r.Path)] = true
		out = append(out, r)
	}
	return out
}

func unreadXDGRoot(home, root string) bool {
	flatpak := filepath.Join(home, ".var", "app", "org.mozilla.firefox")
	for _, p := range [][2]string{
		{filepath.Join(home, ".config", "mozilla", "firefox"), filepath.Join(home, ".mozilla", "firefox")},
		{filepath.Join(flatpak, "config", "mozilla", "firefox"), filepath.Join(flatpak, ".mozilla", "firefox")},
	} {
		if root == p[0] {
			fi, err := os.Stat(p[1])
			return err == nil && fi.IsDir()
		}
	}
	return false
}

// resolved is path with its links followed, or path itself where that fails.
func resolved(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return path
}

// appDataDir is the Windows roaming application data folder (%APPDATA%). Under FOXSYNC_HOME (tests, second-machine
// simulations) it lives inside that home so the real folder is never touched.
func appDataDir(home string) string {
	if os.Getenv("FOXSYNC_HOME") == "" {
		if v := os.Getenv("APPDATA"); filepath.IsAbs(v) {
			return v
		}
	}
	return filepath.Join(home, "AppData", "Roaming")
}

// rootsFor lists the profile roots of one operating system. It takes the OS name so both lists are tested on Linux.
//
// Windows: Firefox keeps profiles.ini in %APPDATA%\Mozilla\Firefox. Waterfox follows the same vendor\name layout,
// %APPDATA%\Waterfox\Waterfox in the current documentation; the older %APPDATA%\Waterfox is listed too (a root with
// no profiles.ini yields nothing, so a wrong guess costs nothing).
func rootsFor(goos, home, appData string) []Root {
	j := func(p ...string) string { return filepath.Join(append([]string{home}, p...)...) }
	if goos == "windows" {
		a := func(p ...string) string { return filepath.Join(append([]string{appData}, p...)...) }
		return []Root{
			{a("Mozilla", "Firefox"), Firefox},
			{a("Waterfox", "Waterfox"), Waterfox},
			{a("Waterfox"), Waterfox},
		}
	}
	return []Root{
		{j(".mozilla", "firefox"), Firefox},
		{j(".config", "mozilla", "firefox"), Firefox},
		{j(".var", "app", "org.mozilla.firefox", ".mozilla", "firefox"), Firefox},
		{j(".var", "app", "org.mozilla.firefox", "config", "mozilla", "firefox"), Firefox}, // where a new install of it starts
		{j("snap", "firefox", "common", ".mozilla", "firefox"), Firefox},
		{j(".waterfox"), Waterfox},
		{j(".var", "app", "net.waterfox.waterfox", ".waterfox"), Waterfox},
	}
}

// Discover reads every root's profiles.ini and installs.ini. Results are deduplicated by profile
// directory and sorted by family, then name.
func Discover(home string, extra []Root) ([]Profile, error) {
	var out []Profile
	seen := map[string]bool{}
	for _, r := range DefaultRoots(home, extra) {
		ps := readRoot(r)
		for _, p := range ps {
			// one folder reached through a link is one profile, under the first name (the one it was always listed by)
			if seen[resolved(p.Path)] {
				continue
			}
			seen[resolved(p.Path)] = true
			out = append(out, p)
		}
	}
	for _, r := range ChromiumRoots(home, extra) {
		for _, p := range readChromiumRoot(r) {
			if seen[p.Path] {
				continue
			}
			seen[p.Path] = true
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Family != out[j].Family {
			return browserRank(out[i].Family) < browserRank(out[j].Family)
		}
		// profile-group members first (by store, then the store's own order), then classic ones by name
		if (out[i].Group != "") != (out[j].Group != "") {
			return out[i].Group != ""
		}
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		if out[i].Group != "" && out[i].order != out[j].order {
			return out[i].order < out[j].order
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// browserRank orders the browsers in listings: Firefox, Waterfox, then the Chromium family.
func browserRank(b string) int {
	switch b {
	case Firefox:
		return 0
	case Waterfox:
		return 1
	}
	for i, c := range ChromiumBrowsers {
		if c == b {
			return 2 + i
		}
	}
	return 100
}

func resolve(root, p string, isRelative bool) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if isRelative || !filepath.IsAbs(p) {
		return filepath.Clean(filepath.Join(root, p))
	}
	return filepath.Clean(p)
}

func readRoot(r Root) []Profile {
	var secs []ini.Section
	data, err := os.ReadFile(filepath.Join(r.Path, "profiles.ini"))
	if err == nil {
		secs = ini.Parse(data)
	}

	// install defaults: [InstallXXXX] Default=<relative path> in profiles.ini, and installs.ini [HASH].
	installDefaults := map[string]bool{}
	for _, s := range secs {
		if strings.HasPrefix(s.Name, "Install") {
			if d := s.Keys["Default"]; d != "" {
				installDefaults[resolve(r.Path, d, true)] = true
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(r.Path, "installs.ini")); err == nil {
		for _, s := range ini.Parse(b) {
			if d := s.Keys["Default"]; d != "" {
				installDefaults[resolve(r.Path, d, true)] = true
			}
		}
	}

	var out []Profile
	for _, s := range secs {
		if !strings.HasPrefix(s.Name, "Profile") {
			continue
		}
		path := s.Keys["Path"]
		if path == "" {
			continue
		}
		abs := resolve(r.Path, path, s.Keys["IsRelative"] == "1")
		p := Profile{
			Family:  r.Family,
			Root:    r.Path,
			Path:    abs,
			Name:    s.Keys["Name"],
			Default: s.Keys["Default"] == "1" || installDefaults[abs],
		}
		if p.Name == "" {
			p.Name = filepath.Base(abs)
		}
		if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
			p.Exists = true
			p.LastVersion, p.LastPlatformDir = readCompat(abs)
			p.Empty = neverUsed(abs)
		}
		out = append(out, p)
	}
	stores := groupStores(r.Path, secs)
	out = mergeGroups(r, out, stores)
	if len(stores) > 0 {
		for i := range out {
			out[i].NotInSwitcher = out[i].Group == "" && out[i].Exists
		}
	}
	return addStrays(r, out)
}

func readCompat(dir string) (version, platformDir string) {
	b, err := os.ReadFile(filepath.Join(dir, "compatibility.ini"))
	if err != nil {
		return "", ""
	}
	if s, ok := ini.Get(ini.Parse(b), "Compatibility"); ok {
		return s.Keys["LastVersion"], s.Keys["LastPlatformDir"]
	}
	return "", ""
}
