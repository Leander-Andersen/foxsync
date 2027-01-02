package discover

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"foxsync/internal/platform"
)

// The Chromium family (DESIGN section 53): Chromium, Chrome, Brave, Vivaldi, Edge, Opera and Opera GX. A profile's "family" field in
// this package is the browser's id, like "firefox" and "waterfox" for the Gecko family; ChromiumBrowsers lists the
// ids of the Chromium family, FamilyOf says which browser family an id belongs to.
const (
	Chromium = "chromium"
	Chrome   = "chrome"
	Brave    = "brave"
	Vivaldi  = "vivaldi"
	Edge     = "edge"
	Opera    = "opera"
	OperaGX  = "operagx"
)

// Browser families (not to be confused with the per-browser Family field of a Profile).
const (
	FamilyGecko    = "gecko"
	FamilyChromium = "chromium"
)

// ChromiumBrowsers lists the browser ids of the Chromium family in display order.
var ChromiumBrowsers = []string{Chromium, Chrome, Brave, Vivaldi, Edge, Opera, OperaGX}

// IsChromium says whether a browser id belongs to the Chromium family.
func IsChromium(browser string) bool {
	for _, b := range ChromiumBrowsers {
		if b == browser {
			return true
		}
	}
	return false
}

// FamilyOf maps a browser id to its family ("" for an unknown id).
func FamilyOf(browser string) string {
	switch {
	case IsChromium(browser):
		return FamilyChromium
	case browser == Firefox || browser == Waterfox:
		return FamilyGecko
	}
	return ""
}

// BrowserTitle is the display name of a browser id.
func BrowserTitle(browser string) string {
	switch browser {
	case Firefox:
		return "Firefox"
	case Waterfox:
		return "Waterfox"
	case Chromium:
		return "Chromium"
	case Chrome:
		return "Chrome"
	case Brave:
		return "Brave"
	case Vivaldi:
		return "Vivaldi"
	case Edge:
		return "Edge"
	case Opera:
		return "Opera"
	case OperaGX:
		return "Opera GX"
	}
	return browser
}

// ChromiumOnWindows is the one switch of the Chromium family on Windows, for all of its browsers. Off, foxsync on Windows
// lists, watches and opens no Chromium-family profile and says so: that is the way back should Microsoft Defender take a
// program that opens those folders for a password stealer. Tried on real Windows with scripts/windows/realuse.py.
var ChromiumOnWindows = true

// localDataDir is %LOCALAPPDATA%; inside FOXSYNC_HOME like appDataDir.
func localDataDir(home string) string {
	if os.Getenv("FOXSYNC_HOME") == "" {
		if v := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(v) {
			return v
		}
	}
	return filepath.Join(home, "AppData", "Local")
}

// windowsChromiumRoots lists the user-data directories of Windows.
func windowsChromiumRoots(local, roaming string) []Root {
	l := func(p ...string) string {
		return filepath.Join(append(append([]string{local}, p...), "User Data")...)
	}
	return []Root{
		{l("Chromium"), Chromium},
		{l("Google", "Chrome"), Chrome},
		{l("BraveSoftware", "Brave-Browser"), Brave},
		{l("Vivaldi"), Vivaldi},
		{l("Microsoft", "Edge"), Edge},
		{filepath.Join(roaming, "Opera Software", "Opera Stable"), Opera},
		{filepath.Join(roaming, "Opera Software", "Opera GX Stable"), OperaGX},
	}
}

// ChromiumRoots lists the user-data directories of the Chromium family relative to home (Linux: native, Flatpak and
// Snap locations; Windows' own on Windows, behind ChromiumOnWindows), plus extras from the configuration.
func ChromiumRoots(home string, extra []Root) []Root {
	return chromiumRootsFor(runtime.GOOS, home, extra)
}

func chromiumRootsFor(goos, home string, extra []Root) []Root {
	if goos == "windows" && !ChromiumOnWindows {
		return nil
	}
	j := func(p ...string) string { return filepath.Join(append([]string{home}, p...)...) }
	roots := []Root{
		{j(".config", "chromium"), Chromium},
		{j(".var", "app", "org.chromium.Chromium", "config", "chromium"), Chromium},
		{j("snap", "chromium", "common", "chromium"), Chromium},
		{j(".config", "google-chrome"), Chrome},
		{j(".var", "app", "com.google.Chrome", "config", "google-chrome"), Chrome},
		{j(".config", "BraveSoftware", "Brave-Browser"), Brave},
		{j(".var", "app", "com.brave.Browser", "config", "BraveSoftware", "Brave-Browser"), Brave},
		// Snap: $HOME of the browser is ~/snap/<name>/<revision> ("current"); Brave's also names its common folder
		{j("snap", "brave", "current", ".config", "BraveSoftware", "Brave-Browser"), Brave},
		{j("snap", "brave", "common", "BraveSoftware", "Brave-Browser"), Brave},
		{j(".config", "vivaldi"), Vivaldi},
		{j("snap", "vivaldi", "current", ".config", "vivaldi"), Vivaldi},
		{j(".var", "app", "com.vivaldi.Vivaldi", "config", "vivaldi"), Vivaldi},
		{j(".config", "microsoft-edge"), Edge},
		{j(".var", "app", "com.microsoft.Edge", "config", "microsoft-edge"), Edge},
		{j(".config", "opera"), Opera},
		{j(".var", "app", "com.opera.Opera", "config", "opera"), Opera},
		{j("snap", "opera", "current", ".config", "opera"), Opera},
		{j(".config", "opera-gx"), OperaGX},
		{j(".var", "app", "com.opera.opera-gx", "config", "opera-gx"), OperaGX},
		{j("snap", "opera-gx", "current", ".config", "opera-gx"), OperaGX},
	}
	if goos == "windows" {
		roots = windowsChromiumRoots(localDataDir(home), appDataDir(home))
	}
	for _, e := range extra {
		if e.Path != "" && IsChromium(e.Family) {
			roots = append(roots, Root{filepath.Clean(e.Path), e.Family})
		}
	}
	return roots
}

// SingleProfile says whether foxsync can only link the profile a browser has, not make further ones (Opera keeps one).
func SingleProfile(browser string) bool { return browser == Opera || browser == OperaGX }

// Unreadable is a browser that is installed here in a way foxsync cannot read, for the profile list to say so.
type Unreadable struct {
	Browser string `json:"browser"`
	Why     string `json:"why"`
}

// installs are the folders in the home that only exist when a browser is installed as a Snap or Flatpak.
var installs = map[string][]struct{ how, dir string }{
	Chromium: {{"Snap", "snap/chromium"}, {"Flatpak", ".var/app/org.chromium.Chromium"}},
	Chrome:   {{"Flatpak", ".var/app/com.google.Chrome"}},
	Brave:    {{"Snap", "snap/brave"}, {"Flatpak", ".var/app/com.brave.Browser"}},
	Vivaldi:  {{"Snap", "snap/vivaldi"}, {"Flatpak", ".var/app/com.vivaldi.Vivaldi"}},
	Edge:     {{"Flatpak", ".var/app/com.microsoft.Edge"}},
	Opera:    {{"Snap", "snap/opera"}, {"Flatpak", ".var/app/com.opera.Opera"}},
	OperaGX:  {{"Snap", "snap/opera-gx"}, {"Flatpak", ".var/app/com.opera.opera-gx"}},
}

// notOnWindows is the one line that names every installed browser while Windows is switched off. It belongs to no
// single browser, so Browser is empty and Why is the whole sentence.
func notOnWindows(roots []Root) []Unreadable {
	var names []string
	for _, r := range roots {
		if fi, err := os.Stat(r.Path); err == nil && fi.IsDir() { // looked at, never opened
			names = append(names, BrowserTitle(r.Family))
		}
	}
	if len(names) == 0 {
		return nil
	}
	list := names[len(names)-1]
	if len(names) > 1 {
		list = strings.Join(names[:len(names)-1], ", ") + " and " + list
	}
	return []Unreadable{{Why: "Not synced on Windows yet: " + list + "."}}
}

// UnreadableBrowsers lists what is installed and yields no profile: a data folder that cannot be opened, a Snap or
// Flatpak whose profile is not where foxsync looks, or one whose settings lie in the data folder itself (an old layout).
func UnreadableBrowsers(home string, extra []Root) []Unreadable {
	if runtime.GOOS == "windows" && !ChromiumOnWindows {
		return notOnWindows(windowsChromiumRoots(localDataDir(home), appDataDir(home)))
	}
	var out []Unreadable
	roots := ChromiumRoots(home, extra)
	for _, b := range ChromiumBrowsers {
		for _, r := range roots {
			if r.Family != b {
				continue
			}
			ents, err := os.ReadDir(r.Path)
			switch {
			case errors.Is(err, fs.ErrNotExist):
			case err != nil:
				out = append(out, Unreadable{b, "its data folder " + r.Path + " cannot be opened"})
			case len(readChromiumRoot(r)) == 0:
				for _, e := range ents {
					if e.Name() == "Preferences" {
						out = append(out, Unreadable{b, "it keeps its profile in a way foxsync does not know yet (" + r.Path + ")"})
					}
				}
			}
		}
		for _, in := range installs[b] {
			dir := filepath.Join(home, filepath.FromSlash(in.dir))
			if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
				continue
			}
			found := false
			for _, r := range roots {
				if r.Family == b && strings.HasPrefix(r.Path, dir+string(filepath.Separator)) && len(readChromiumRoot(r)) > 0 {
					found = true
				}
			}
			if !found {
				out = append(out, Unreadable{b, "installed as " + in.how + ", but foxsync finds no profile of it; start it once, then look again"})
			}
		}
	}
	return out
}

// profileDirRE: the folder names Chromium gives profiles.
var profileDirRE = regexp.MustCompile(`^(Default|Profile [0-9]+)$`)

// ValidProfileDirName says whether name is a profile folder name Chromium itself would use.
func ValidProfileDirName(name string) bool { return profileDirRE.MatchString(name) }

type chromiumLocalState struct {
	Profile struct {
		InfoCache map[string]struct {
			Name string `json:"name"`
		} `json:"info_cache"`
		LastUsed string `json:"last_used"`
	} `json:"profile"`
}

// ReadLocalState parses the user-data directory's Local State (profile.info_cache) into folder name -> display name.
func ReadLocalState(root string) (names map[string]string, lastUsed string, err error) {
	b, err := os.ReadFile(filepath.Join(root, "Local State"))
	if err != nil {
		return nil, "", err
	}
	var ls chromiumLocalState
	if err := json.Unmarshal(b, &ls); err != nil {
		return nil, "", fmt.Errorf("Local State: %w", err)
	}
	names = map[string]string{}
	for dir, v := range ls.Profile.InfoCache {
		names[dir] = v.Name
	}
	return names, ls.Profile.LastUsed, nil
}

// readChromiumRoot lists the profiles of one user-data directory: those Local State lists, plus profile-looking
// folders (Default, Profile N with a Preferences file) it does not list.
func readChromiumRoot(r Root) []Profile {
	if fi, err := os.Stat(r.Path); err != nil || !fi.IsDir() {
		return nil
	}
	names, last, err := ReadLocalState(r.Path)
	if err != nil {
		names = map[string]string{}
	}
	seen := map[string]bool{}
	var out []Profile
	add := func(dir, name string, listed bool) {
		abs := filepath.Join(r.Path, dir)
		if seen[abs] || !profileDirRE.MatchString(dir) {
			return
		}
		seen[abs] = true
		p := Profile{Family: r.Family, Root: r.Path, Path: abs, Name: name, Default: dir == "Default" && last == "" || dir == last}
		if p.Name == "" {
			p.Name = dir
		}
		if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
			p.Exists = true
			p.Empty = chromiumNeverUsed(abs)
			p.LastVersion = chromiumLastVersion(r.Path)
		} else if !listed {
			return
		}
		out = append(out, p)
	}
	for dir, name := range names {
		add(dir, name, true)
	}
	if ents, err := os.ReadDir(r.Path); err == nil {
		for _, de := range ents {
			if !de.IsDir() || !profileDirRE.MatchString(de.Name()) {
				continue
			}
			if _, err := os.Stat(filepath.Join(r.Path, de.Name(), "Preferences")); err == nil {
				add(de.Name(), "", false)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := filepath.Base(out[i].Path), filepath.Base(out[j].Path)
		if (a == "Default") != (b == "Default") {
			return a == "Default"
		}
		ai, bi := profileNumber(a), profileNumber(b)
		if ai != bi {
			return ai < bi
		}
		return a < b
	})
	return out
}

func profileNumber(dir string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(dir, "Profile "))
	return n
}

// chromiumNeverUsed: a profile folder without a Preferences file has never been started.
func chromiumNeverUsed(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "Preferences"))
	return err != nil
}

func chromiumLastVersion(root string) string {
	if runtime.GOOS == "windows" {
		return "" // on Windows only the files that sync, and Local State for the list, are opened
	}
	b, err := os.ReadFile(filepath.Join(root, "Last Version"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// ChromiumRootOf returns the user-data directory a Chromium profile folder lives in ("" when dir does not look like a
// Chromium profile: its parent has no Local State and the folder is not named like a Chromium profile).
func ChromiumRootOf(dir string) string {
	if !profileDirRE.MatchString(filepath.Base(dir)) {
		return ""
	}
	root := filepath.Dir(dir)
	if _, err := os.Stat(filepath.Join(root, "Local State")); err != nil {
		if _, err := os.Stat(filepath.Join(dir, "Preferences")); err != nil {
			return ""
		}
	}
	return root
}

// ChromiumInUse reports whether a Chromium-family browser has the user-data directory open: SingletonLock is a symlink
// "<host>-<pid>"; a live process on this host whose command line is a Chromium-family browser, or a lock of another
// host, counts as in use. In a sandbox (Flatpak, Snap) the pid belongs to another pid namespace and cannot be
// checked, so a lock that names this host counts, unless the Flatpak is certainly not running (flatpak.go). A stale lock (dead pid, or a pid that is another program now) does
// not.
func ChromiumInUse(root string) (bool, string) {
	if runtime.GOOS == "windows" {
		return chromiumLockfileHeld(root, openForWrite)
	}
	if in, why := chromiumSingletonInUse(root); in {
		return true, why
	}
	return chromiumLocksHeld(root)
}

// openForWrite opens an existing file for writing and closes it at once.
func openForWrite(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return f.Close()
}

// chromiumLockfileHeld is the Windows check: the browser holds "lockfile" in the user-data directory, shared for reading
// only and deleted when it ends (chrome/browser/process_singleton_win.cc), so it cannot be opened for writing while the
// browser runs. Nothing else in the profile is touched. Unknown counts as in use.
func chromiumLockfileHeld(root string, open func(string) error) (bool, string) {
	switch err := open(filepath.Join(root, "lockfile")); {
	case err == nil, errors.Is(err, fs.ErrNotExist): // none, or one a crash left behind
		return false, ""
	default:
		return true, "the browser's lockfile is held"
	}
}

// chromiumLocksHeld is the second look, for a browser in another pid namespace (a sandbox, a container, a different
// user) whose SingletonLock names a pid this process cannot see: the browser's LevelDB stores keep an fcntl lock for as
// long as it runs, and the kernel answers for every namespace. A lock that is held, or a file that cannot be probed,
// counts as in use (unknown = in use); a store that does not exist is no sign of anything.
func chromiumLocksHeld(root string) (bool, string) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return false, ""
	}
	for _, de := range ents {
		if !de.IsDir() || !profileDirRE.MatchString(de.Name()) {
			continue
		}
		for _, rel := range []string{"Local Storage/leveldb/LOCK", "Session Storage/LOCK", "Sync Data/LevelDB/LOCK", "IndexedDB/LOCK"} {
			f := filepath.Join(root, de.Name(), filepath.FromSlash(rel))
			held, err := platform.FileHeld(f)
			switch {
			case err != nil && os.IsNotExist(err):
			case err != nil:
				return true, fmt.Sprintf("%s cannot be checked (%v), so the browser may be running", rel, err)
			case held:
				return true, fmt.Sprintf("%s is locked by a running browser", rel)
			}
		}
	}
	return false, ""
}

func chromiumSingletonInUse(root string) (bool, string) {
	target, err := os.Readlink(filepath.Join(root, "SingletonLock"))
	if err != nil {
		return false, ""
	}
	i := strings.LastIndexByte(target, '-')
	if i <= 0 {
		return false, ""
	}
	host, pidS := target[:i], target[i+1:]
	pid, err := strconv.Atoi(pidS)
	if err != nil || pid <= 0 {
		return false, ""
	}
	if !isLocalHost(host) {
		return true, "lock held from another host (" + host + ")"
	}
	if flatpakAppID(root) != "" && socketSilent(root) && flatpakNotRunning(root) {
		return false, "" // the Flatpak is certainly not running: a crash or a kill left the lock
	}
	if strings.Contains(root, "/.var/app/") || strings.Contains(root, "/snap/") {
		return true, "the browser's lock file is present (sandboxed browser)"
	}
	if !platform.PidAlive(pid) {
		return false, "" // dead pid: a stale lock left by a crash
	}
	cmd, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return true, fmt.Sprintf("lock held by live pid %d", pid)
	}
	low := strings.ToLower(string(cmd))
	for _, w := range []string{"chrom", "brave", "vivaldi", "edge", "opera"} {
		if strings.Contains(low, w) {
			return true, fmt.Sprintf("lock held by live pid %d", pid)
		}
	}
	return false, "" // the pid is another program: the lock is stale
}
