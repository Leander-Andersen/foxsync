package launch

import (
	"os"
	"path/filepath"

	"foxsync/internal/discover"
)

// windowsExeNames are the program file names of each family on Windows.
var windowsExeNames = map[string][]string{
	"firefox":  {"firefox.exe"},
	"waterfox": {"waterfox.exe"},
	"chromium": {"chrome.exe"},
	"chrome":   {"chrome.exe"},
	"brave":    {"brave.exe"},
	"vivaldi":  {"vivaldi.exe"},
	"edge":     {"msedge.exe"},
	"opera":    {"opera.exe"},
	"operagx":  {"opera.exe"},
}

// noAppPaths: the program name is another browser's too, so the registry's "App Paths" could name the wrong one.
var noAppPaths = map[string]bool{"chromium": true, "opera": true, "operagx": true}

// windowsChromiumDirs: where the installers of the Chromium family put the program, below Program Files or LOCALAPPDATA.
var windowsChromiumDirs = map[string][]string{
	"chromium": {"Chromium", "Application"},
	"chrome":   {"Google", "Chrome", "Application"},
	"brave":    {"BraveSoftware", "Brave-Browser", "Application"},
	"vivaldi":  {"Vivaldi", "Application"},
	"edge":     {"Microsoft", "Edge", "Application"},
	"opera":    {"Opera"},
	"operagx":  {"Opera GX"},
}

// windowsInstallDirs lists the folders the browsers' installers use, most likely first. getenv is a parameter so
// the list is tested on Linux. (Firefox: Program Files\Mozilla Firefox, also per-user in
// %LOCALAPPDATA%\Mozilla Firefox; Waterfox: Program Files\Waterfox, or %LOCALAPPDATA%\Waterfox for a per-user install.)
func windowsInstallDirs(family string, getenv func(string) string) []string {
	var dirs []string
	add := func(base string, parts ...string) {
		if base != "" {
			dirs = append(dirs, filepath.Join(append([]string{base}, parts...)...))
		}
	}
	if sub, ok := windowsChromiumDirs[family]; ok {
		if !discover.ChromiumOnWindows {
			return nil
		}
		for _, v := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)", "LOCALAPPDATA"} {
			add(getenv(v), sub...)
		}
		add(getenv("LOCALAPPDATA"), append([]string{"Programs"}, sub...)...)
		return dirs
	}
	name := "Mozilla Firefox"
	if family == "waterfox" {
		name = "Waterfox"
	}
	add(getenv("ProgramFiles"), name)
	add(getenv("ProgramW6432"), name)
	add(getenv("ProgramFiles(x86)"), name)
	add(getenv("LOCALAPPDATA"), name)
	add(getenv("LOCALAPPDATA"), "Programs", name)
	return dirs
}

// firstExisting returns the first dir\exe that is a regular file.
func firstExisting(dirs []string, exes []string) string {
	for _, d := range dirs {
		for _, e := range exes {
			p := filepath.Join(d, e)
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
				return p
			}
		}
	}
	return ""
}
