package service

import (
	"errors"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"foxsync/internal/paths"
)

var taskCommand = regexp.MustCompile(`(?s)<Command>(.*?)</Command>`)

// AutostartState says what starts the background sync at login: on is an entry that is switched on, off describes one
// that exists and is switched off. InstalledMethod only looks whether the files exist, which is not enough.
func AutostartState(env paths.Env, goos string, taskQuery func() (string, error)) (on, off string) {
	switch method := InstalledMethod(env); method {
	case "":
		return "", ""
	case Startup:
		switch s := SignInState(env); {
		case !s.Want:
			return "", ""
		case s.OffInWindows:
			return "", "it is switched off in Windows' startup settings"
		case !s.Present:
			return "", "its startup entry is gone"
		}
		return Startup, ""
	case Task:
		if goos != "windows" || os.Getenv("FOXSYNC_HOME") != "" || taskQuery == nil {
			return method, ""
		}
		xml, err := taskQuery()
		switch {
		case errors.Is(err, ErrTaskTaken):
			return "", "the scheduled task \"foxsync\" now belongs to another account on this computer, so this account has none"
		case err != nil:
			return "", "the scheduled task is not registered, or cannot be read"
		case strings.Contains(strings.ToLower(xml), "<enabled>false</enabled>"):
			return "", "the scheduled task is disabled"
		}
		if m := taskCommand.FindStringSubmatch(xml); m != nil {
			if p := strings.Trim(strings.TrimSpace(html.UnescapeString(m[1])), `"`); !fileExists(p) {
				return "", "the scheduled task starts a program that is not there (" + p + ")"
			}
		}
		return method, ""
	}
	// Linux: there can be more than one entry; one that is switched on is enough
	unit := filepath.Join(env.XDGConfig, "systemd", "user", "foxsync.service")
	if fileExists(unit) {
		if fileExists(filepath.Join(env.XDGConfig, "systemd", "user", "default.target.wants", "foxsync.service")) && !masked(unit) {
			return Systemd, ""
		}
		off = "the user service is there but not enabled"
	}
	if b, err := os.ReadFile(filepath.Join(env.XDGConfig, "autostart", "foxsync.desktop")); err == nil {
		if desktopOff(string(b)) {
			off = "the startup entry is switched off"
		} else {
			return Autostart, ""
		}
	}
	if InstalledMethod(env) == Cron {
		return Cron, ""
	}
	return "", off
}

func masked(unit string) bool {
	t, err := os.Readlink(unit)
	return err == nil && t == os.DevNull
}

// desktopOff: the [Desktop Entry] keys a desktop's "startup applications" settings write to switch an entry off.
func desktopOff(text string) bool {
	in := false
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			in = l == "[Desktop Entry]"
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !in || !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.ToLower(strings.TrimSpace(v))
		if (k == "Hidden" && v == "true") || (k == "X-GNOME-Autostart-enabled" && v == "false") {
			return true
		}
	}
	return false
}
