//go:build !windows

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
