package launch

import (
	"os"
	"path/filepath"
)

// windowsExeNames are the program file names of each family on Windows.
var windowsExeNames = map[string][]string{
	"firefox":  {"firefox.exe"},
	"waterfox": {"waterfox.exe"},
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
