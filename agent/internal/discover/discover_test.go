package discover

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProfilesIni(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".mozilla", "firefox")
	abs := filepath.Join(home, "elsewhere", "abs-profile")
	write(t, filepath.Join(root, "profiles.ini"), fmt.Sprintf(`[Install4F96D1932A9F858E]
Default=rel.default-release
Locked=1

[Profile2]
Name=absolute
IsRelative=0
Path=%s

[Profile1]
Name=work
IsRelative=1
Path=rel.work

[Profile0]
Name=default-release
IsRelative=1
Path=rel.default-release
Default=1

[General]
StartWithLastProfile=1
`, abs))
	os.MkdirAll(filepath.Join(root, "rel.default-release"), 0o755)
	os.MkdirAll(filepath.Join(root, "rel.work"), 0o755)
	os.MkdirAll(abs, 0o755)
	write(t, filepath.Join(root, "rel.work", "compatibility.ini"), "[Compatibility]\nLastVersion=128.0_20240101/20240101\nLastPlatformDir=/usr/lib/firefox\n")

	wroot := filepath.Join(home, ".waterfox")
	write(t, filepath.Join(wroot, "profiles.ini"), "[Profile0]\nName=wf\nIsRelative=1\nPath=wf.default\n")
	write(t, filepath.Join(wroot, "installs.ini"), "[ABCDEF]\nDefault=wf.default\nLocked=1\n")
	os.MkdirAll(filepath.Join(wroot, "wf.default"), 0o755)

	ps, err := Discover(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 4 {
		t.Fatalf("got %d profiles: %+v", len(ps), ps)
	}
	by := map[string]Profile{}
	for _, p := range ps {
		by[p.Family+":"+p.Name] = p
	}
	if p := by["firefox:absolute"]; p.Path != abs || !p.Exists || p.Default {
		t.Errorf("absolute: %+v", p)
	}
	if p := by["firefox:work"]; p.Path != filepath.Join(root, "rel.work") || p.Default || p.LastVersion == "" {
		t.Errorf("work: %+v", p)
	}
	if p := by["firefox:default-release"]; !p.Default {
		t.Errorf("default-release not default: %+v", p)
	}
	if p := by["waterfox:wf"]; !p.Default || p.Family != Waterfox {
		t.Errorf("waterfox: %+v", p)
	}
}

func TestInUseLockSymlink(t *testing.T) {
	dir := t.TempDir()
	if in, _ := InUse(dir); in {
		t.Fatal("empty dir in use")
	}
	lock := filepath.Join(dir, "lock")
	// live pid on this host
	os.Symlink(fmt.Sprintf("127.0.0.1+%d", os.Getpid()), lock)
	if in, why := InUse(dir); !in {
		t.Fatalf("live pid not detected (%s)", why)
	}
	os.Remove(lock)
	// stale lock: pid that cannot exist
	os.Symlink("127.0.0.1+999999999", lock)
	if in, _ := InUse(dir); in {
		t.Fatal("stale lock reported in use")
	}
	os.Remove(lock)
	// foreign host: conservative
	os.Symlink("203.0.113.9+4242", lock)
	if in, _ := InUse(dir); !in {
		t.Fatal("foreign-host lock should count as in use")
	}
}

func TestHelperHoldLock(t *testing.T) {
	file := os.Getenv("FOXSYNC_TEST_HOLD")
	if file == "" {
		t.Skip("helper process only")
	}
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fl := syscall.Flock_t{Type: syscall.F_WRLCK}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &fl); err != nil {
		t.Fatal(err)
	}
	fmt.Println("locked")
	time.Sleep(30 * time.Second)
}

func TestInUseParentlock(t *testing.T) {
	dir := t.TempDir()
	pl := filepath.Join(dir, ".parentlock")
	os.WriteFile(pl, nil, 0o600)
	if in, _ := InUse(dir); in {
		t.Fatal("unlocked .parentlock reported in use")
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperHoldLock")
	cmd.Env = append(os.Environ(), "FOXSYNC_TEST_HOLD="+pl)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		if sc.Text() == "locked" {
			break
		}
	}
	if in, why := InUse(dir); !in {
		t.Fatalf("held .parentlock not detected (%s)", why)
	}
	cmd.Process.Kill()
	cmd.Wait()
	if in, _ := InUse(dir); in {
		t.Fatal("lock still reported after holder died")
	}
}

func TestInUseFirefoxLockFormat(t *testing.T) {
	// Firefox writes "<ip>:+<pid>"
	dir := t.TempDir()
	os.Symlink(fmt.Sprintf("127.0.0.1:+%d", os.Getpid()), filepath.Join(dir, "lock"))
	if in, _ := InUse(dir); !in {
		t.Fatal("live <ip>:+<pid> lock not recognised")
	}
	os.Remove(filepath.Join(dir, "lock"))
	os.Symlink("127.0.0.1:+999999999", filepath.Join(dir, "lock"))
	if in, _ := InUse(dir); in {
		t.Fatal("stale <ip>:+<pid> lock reported in use")
	}
}
