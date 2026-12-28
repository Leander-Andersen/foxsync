package discover

import (
	"bytes"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"foxsync/internal/platform"
)

// A Flatpak browser writes its own process number into its lock, a number of the sandbox that means nothing outside it
// (it is often 2). A lock left by a crash or a kill would therefore hold the profile "open" until the next clean close.
// Such a lock is stale only when it is certain that no instance of that app runs; every doubt means open.

var (
	procDir = "/proc"
	// flatpakRuntimeDirs are the places Flatpak keeps its list of running instances (<dir>/.flatpak).
	flatpakRuntimeDirs = func() []string {
		return []string{os.Getenv("XDG_RUNTIME_DIR"), "/run/user/" + strconv.Itoa(os.Getuid())}
	}
	flatpakAppRE = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)+$`)
)

// flatpakAppID names the Flatpak app whose private folder path lies in ("" for none).
func flatpakAppID(path string) string {
	_, rest, ok := strings.Cut(filepath.ToSlash(path), "/.var/app/")
	id, _, _ := strings.Cut(rest, "/")
	if !ok || !flatpakAppRE.MatchString(id) {
		return ""
	}
	return id
}

// flatpakNotRunning reports that no instance of the app that owns path runs for this person: not in Flatpak's list of
// instances, and no process of theirs belongs to it (control group, .flatpak-info, launcher).
func flatpakNotRunning(path string) bool {
	id := flatpakAppID(path)
	return id != "" && runtime.GOOS == "linux" && noFlatpakInstance(id) && noFlatpakProcess(id)
}

func gone(err error) bool { return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) }

func namesApp(info []byte, id string) bool {
	return slices.Contains(strings.Split(string(info), "\n"), "name="+id)
}

var childPidRE = regexp.MustCompile(`"child-pid"\s*:\s*([0-9]+)`)

func noFlatpakInstance(id string) bool {
	looked := false
	for _, dir := range flatpakRuntimeDirs() {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(dir); err != nil {
			if gone(err) {
				continue
			}
			return false
		}
		looked = true
		list := filepath.Join(dir, ".flatpak")
		ents, err := os.ReadDir(list)
		if err != nil {
			if gone(err) {
				continue
			}
			return false
		}
		for _, e := range ents {
			if _, err := strconv.ParseUint(e.Name(), 10, 64); err != nil || !e.IsDir() {
				continue
			}
			info, err := os.ReadFile(filepath.Join(list, e.Name(), "info"))
			if err != nil && !gone(err) {
				return false
			}
			starting := err != nil // no info yet: any app's
			if !starting && !namesApp(info, id) {
				continue
			}
			known := false
			var pids []string
			if b, err := os.ReadFile(filepath.Join(list, e.Name(), "pid")); err == nil {
				pids = append(pids, strings.TrimSpace(string(b)))
			} else if !gone(err) {
				return false
			}
			if b, err := os.ReadFile(filepath.Join(list, e.Name(), "bwrapinfo.json")); err == nil {
				if m := childPidRE.FindSubmatch(b); m != nil {
					pids = append(pids, string(m[1]))
				}
			} else if !gone(err) {
				return false
			}
			for _, s := range pids {
				pid, err := strconv.Atoi(s)
				if err != nil || pid <= 0 || platform.PidAlive(pid) {
					return false
				}
				known = true
			}
			if !known && !starting {
				return false
			}
		}
	}
	return looked
}

func noFlatpakProcess(id string) bool {
	ents, err := os.ReadDir(procDir)
	if err != nil {
		return false
	}
	// systemd writes "-" in a unit name as \x2d
	scopes := []string{"app-flatpak-" + id + "-", "app-flatpak-" + strings.ReplaceAll(id, "-", `\x2d`) + "-"}
	seen := false
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		dir := filepath.Join(procDir, e.Name())
		fi, err := os.Stat(dir)
		if err != nil {
			if gone(err) {
				continue
			}
			return false
		}
		if !platform.OwnedByMe(fi) {
			continue
		}
		cg, err := os.ReadFile(filepath.Join(dir, "cgroup"))
		if err != nil {
			if gone(err) {
				continue
			}
			return false
		}
		cmd, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err != nil {
			if gone(err) {
				continue
			}
			return false
		}
		seen = true
		for _, s := range scopes {
			if strings.Contains(string(cg), s) {
				return false
			}
		}
		args := strings.Split(string(bytes.TrimRight(cmd, "\x00")), "\x00")
		if base := filepath.Base(args[0]); (base == "flatpak" || base == "bwrap") && slices.Contains(args, id) {
			return false // the launcher
		}
		info, err := os.ReadFile(filepath.Join(dir, "root", ".flatpak-info"))
		switch {
		case err == nil:
			if namesApp(info, id) {
				return false
			}
		case !gone(err) && strings.HasPrefix(args[0], "/app/"):
			return false // some Flatpak's program that will not say whose
		}
	}
	return seen // a process list without a single process of mine says nothing
}

// socketSilent reports that nothing answers on the browser's SingletonSocket. A Flatpak's /tmp is its own, so the
// socket of a running one is usually not reachable either: this can only add doubt.
func socketSilent(root string) bool {
	target, err := os.Readlink(filepath.Join(root, "SingletonSocket"))
	if err != nil {
		return gone(err)
	}
	c, err := net.DialTimeout("unix", target, time.Second)
	if err == nil {
		_ = c.Close()
		return false
	}
	return gone(err) || errors.Is(err, syscall.ECONNREFUSED)
}
