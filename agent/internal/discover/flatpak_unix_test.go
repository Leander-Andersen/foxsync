//go:build !windows

package discover

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

// The lock of a Flatpak browser names a process of the sandbox (here: one that is alive on the host), so only the
// absence of the app says that it is stale.
func TestFlatpakLockOfAKilledBrowser(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Flatpak is Linux only")
	}
	const app = "org.example.Browser"
	host, _ := os.Hostname()
	me := strconv.Itoa(os.Getpid())
	put := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldProc, oldRun := procDir, flatpakRuntimeDirs
	t.Cleanup(func() { procDir, flatpakRuntimeDirs = oldProc, oldRun })
	cases := []struct {
		name string
		open bool
		set  func(root, run, proc string)
	}{
		{"killed", false, func(string, string, string) {}},
		{"dead instance left in the list", false, func(_, run, _ string) {
			put(run+"/.flatpak/11/info", "[Application]\nname="+app+"\n")
			put(run+"/.flatpak/11/pid", "999999999")
		}},
		{"another app runs", false, func(_, run, proc string) {
			put(run+"/.flatpak/11/info", "[Application]\nname=org.example.Other\n")
			put(run+"/.flatpak/11/pid", me)
			put(proc+"/77/root/.flatpak-info", "[Application]\nname=org.example.Other\n")
		}},
		{"running, in the list", true, func(_, run, _ string) {
			put(run+"/.flatpak/11/info", "[Application]\nname="+app+"\n")
			put(run+"/.flatpak/11/pid", me)
		}},
		{"running, control group", true, func(_, _, proc string) { put(proc+"/77/cgroup", "0::/x/app-flatpak-"+app+"-5.scope\n") }},
		{"running, flatpak-info", true, func(_, _, proc string) { put(proc+"/77/root/.flatpak-info", "[Application]\nname="+app+"\n") }},
		{"starting", true, func(_, _, proc string) { put(proc+"/77/cmdline", "/usr/bin/flatpak\x00run\x00"+app+"\x00") }},
		{"unreadable control group", true, func(_, _, proc string) {
			_ = os.Remove(proc + "/77/cgroup")
			_ = os.Mkdir(proc+"/77/cgroup", 0o700)
		}},
		{"unreadable instance list", true, func(_, run, _ string) { put(run+"/.flatpak", "not a folder") }},
		{"instance without a process number", true, func(_, run, _ string) { put(run+"/.flatpak/11/info", "name="+app+"\n") }},
		{"no runtime folder to look in", true, func(_, run, _ string) { _ = os.RemoveAll(run) }},
		{"empty process list", true, func(_, _, proc string) { _ = os.RemoveAll(proc + "/77") }},
		{"the socket answers", true, func(root, _, _ string) {
			sock := filepath.Join(t.TempDir(), "s")
			l, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { l.Close() })
			_ = os.Symlink(sock, filepath.Join(root, "SingletonSocket"))
		}},
		{"another host", true, func(root, _, _ string) {
			_ = os.Remove(filepath.Join(root, "SingletonLock"))
			_ = os.Symlink("elsewhere-2", filepath.Join(root, "SingletonLock"))
		}},
	}
	for _, c := range cases {
		base := t.TempDir()
		root, run, proc := base+"/.var/app/"+app+"/config/browser", base+"/run", base+"/proc"
		put(root+"/Default/Preferences", "{}")
		put(proc+"/77/cgroup", "0::/user.slice\n")
		put(proc+"/77/cmdline", "/bin/sh\x00")
		if err := os.MkdirAll(run, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(host+"-"+me, filepath.Join(root, "SingletonLock")); err != nil {
			t.Fatal(err)
		}
		procDir, flatpakRuntimeDirs = proc, func() []string { return []string{run} }
		c.set(root, run, proc)
		// the same facts for a Firefox-family Flatpak, whose lock is "<ip>:+<pid>" (no socket there)
		ff := base + "/.var/app/" + app + "/.firefox/p"
		put(ff+"/prefs.js", "")
		ffLock := "127.0.0.1:+" + me
		if c.name == "another host" {
			ffLock = "192.0.2.1:+2"
		}
		if err := os.Symlink(ffLock, ff+"/lock"); err != nil {
			t.Fatal(err)
		}
		if open, why := InUse(ff); open != (c.open && c.name != "the socket answers") {
			t.Errorf("%s: Firefox open = %v (%s)", c.name, open, why)
		}
		if open, why := ChromiumInUse(root); open != c.open {
			t.Errorf("%s: open = %v (%s), want %v", c.name, open, why, c.open)
		}
		if _, err := os.Lstat(filepath.Join(root, "SingletonLock")); err != nil {
			t.Errorf("%s: the browser's lock was touched: %v", c.name, err)
		}
	}
}
