package discover

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func mk(t *testing.T, p string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const localState = `{"profile":{"info_cache":{"Default":{"name":"Work"},"Profile 2":{"name":"Shop"},"Profile 9":{"name":"Gone"}},"last_used":"Profile 2"},"os_crypt":{"encrypted_key":"x"}}`

func TestDiscoverChromiumFamily(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home) // never the real %APPDATA% / %LOCALAPPDATA%
	root := filepath.Join(home, ".config", "chromium")
	mk(t, filepath.Join(root, "Local State"), localState)
	mk(t, filepath.Join(root, "Default", "Preferences"), "{}")
	mk(t, filepath.Join(root, "Profile 2", "Preferences"), "{}")
	mk(t, filepath.Join(root, "Profile 3", "Preferences"), "{}") // not in Local State, but a profile folder
	mk(t, filepath.Join(root, "System Profile", "Preferences"), "{}")
	mk(t, filepath.Join(root, "Crash Reports", "x"), "")
	brave := filepath.Join(home, ".var", "app", "com.brave.Browser", "config", "BraveSoftware", "Brave-Browser")
	mk(t, filepath.Join(brave, "Local State"), `{"profile":{"info_cache":{"Default":{"name":"Person 1"}}}}`)
	if err := os.MkdirAll(filepath.Join(brave, "Default"), 0o755); err != nil {
		t.Fatal(err)
	}
	ps, err := Discover(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Profile{}
	for _, p := range ps {
		got[p.Family+":"+filepath.Base(p.Path)] = p
	}
	for _, k := range []string{"chromium:Default", "chromium:Profile 2", "chromium:Profile 3", "chromium:Profile 9", "brave:Default"} {
		if _, ok := got[k]; !ok {
			t.Errorf("missing %s in %v", k, got)
		}
	}
	if len(ps) != 5 {
		t.Errorf("%d profiles, want 5", len(ps))
	}
	if p := got["chromium:Default"]; p.Name != "Work" || !p.Exists || p.Empty || p.Root != root {
		t.Errorf("Default: %+v", p)
	}
	if p := got["chromium:Profile 2"]; p.Name != "Shop" || !p.Default {
		t.Errorf("Profile 2 is the last used one: %+v", p)
	}
	if p := got["chromium:Profile 9"]; p.Exists {
		t.Errorf("Profile 9 does not exist on disk: %+v", p)
	}
	if p := got["brave:Default"]; !p.Empty || p.Name != "Person 1" {
		t.Errorf("a never started profile: %+v", p)
	}
	if p := got["chromium:Profile 3"]; p.Name != "Profile 3" {
		t.Errorf("unlisted profile: %+v", p)
	}
	if FamilyOf("brave") != FamilyChromium || FamilyOf("waterfox") != FamilyGecko || FamilyOf("opera") != FamilyChromium || FamilyOf("netscape") != "" {
		t.Error("FamilyOf")
	}
}

func TestChromiumInUse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs the Linux SingletonLock symlink, bash and /proc")
	}
	root := filepath.Join(t.TempDir(), "chromium")
	mk(t, filepath.Join(root, "Local State"), "{}")
	mk(t, filepath.Join(root, "Default", "Preferences"), "{}")
	prof := filepath.Join(root, "Default")
	if in, _ := InUse(prof); in {
		t.Fatal("no lock, not in use")
	}
	host, _ := os.Hostname()
	// a live process that looks like the browser
	cmd := exec.Command("bash", "-c", "exec -a chromium-test sleep 30")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	lock := filepath.Join(root, "SingletonLock")
	if err := os.Symlink(host+"-"+itoa(cmd.Process.Pid), lock); err != nil {
		t.Fatal(err)
	}
	waitCmdline(t, cmd.Process.Pid)
	if in, why := InUse(prof); !in {
		t.Fatalf("a live browser holds the lock, got %v %q", in, why)
	}
	// the same pid as another program: the lock is stale
	_ = os.Remove(lock)
	other := exec.Command("sleep", "30")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	if err := os.Symlink(host+"-"+itoa(other.Process.Pid), lock); err != nil {
		t.Fatal(err)
	}
	if in, _ := InUse(prof); in {
		t.Fatal("a pid that is another program is a stale lock")
	}
	// a dead pid
	_ = os.Remove(lock)
	if err := os.Symlink(host+"-999999999", lock); err != nil {
		t.Fatal(err)
	}
	if in, _ := InUse(prof); in {
		t.Fatal("dead pid is a stale lock")
	}
	// another host: in use, conservatively
	_ = os.Remove(lock)
	if err := os.Symlink("some-other-machine-123", lock); err != nil {
		t.Fatal(err)
	}
	if in, _ := InUse(prof); !in {
		t.Fatal("a lock of another host counts as in use")
	}
}

func itoa(n int) string {
	b := []byte{}
	if n == 0 {
		return "0"
	}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func waitCmdline(t *testing.T, pid int) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if b, err := os.ReadFile("/proc/" + itoa(pid) + "/cmdline"); err == nil && len(b) > 0 && string(b[:8]) == "chromium" {
			return
		}
		exec.Command("sleep", "0.02").Run()
	}
}
