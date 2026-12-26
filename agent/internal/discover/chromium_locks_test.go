package discover

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// A browser in another pid namespace leaves a SingletonLock this process cannot judge (the pid is dead or means
// something else here); its LevelDB lock file is still locked, and the kernel says so.
func TestChromiumInUseSeesAnFcntlLockWithoutAVisiblePid(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SingletonLock symlinks and fcntl locks are Linux only")
	}
	root := filepath.Join(t.TempDir(), "chromium")
	mk(t, filepath.Join(root, "Local State"), "{}")
	mk(t, filepath.Join(root, "Default", "Preferences"), "{}")
	lock := filepath.Join(root, "Default", "Local Storage", "leveldb", "LOCK")
	mk(t, lock, "")
	host, _ := os.Hostname()
	if err := os.Symlink(host+"-999999999", filepath.Join(root, "SingletonLock")); err != nil { // a pid of no process here
		t.Fatal(err)
	}
	prof := filepath.Join(root, "Default")
	if in, why := InUse(prof); in {
		t.Fatalf("nothing holds it yet, got %q", why)
	}
	cmd := exec.Command("python3", "-I", "-c", "import fcntl,sys,time\nf=open(sys.argv[1],'r+')\nfcntl.lockf(f,fcntl.LOCK_EX)\nprint('locked',flush=True)\ntime.sleep(60)", lock)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if l, _ := bufio.NewReader(out).ReadString('\n'); l != "locked\n" {
		t.Skip("could not lock the file")
	}
	if in, why := InUse(prof); !in {
		t.Fatalf("a locked LevelDB LOCK means the browser runs, got %v %q", in, why)
	}
	// without any Singleton symlink at all the lock still counts
	_ = os.Remove(filepath.Join(root, "SingletonLock"))
	if in, _ := InUse(prof); !in {
		t.Fatal("no symlink, held lock")
	}
	// a store that cannot be probed counts as in use
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if err := os.Chmod(filepath.Dir(lock), 0o000); err == nil {
		defer os.Chmod(filepath.Dir(lock), 0o755)
		if os.Geteuid() != 0 {
			if in, _ := InUse(prof); !in {
				t.Fatal("unknown must count as in use")
			}
		}
	}
}
