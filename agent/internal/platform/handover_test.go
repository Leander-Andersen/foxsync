//go:build !windows

package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

func TestOwnOnlyHandsAStarterOverToThePersonsOwnCopy(t *testing.T) {
	system, home := t.TempDir(), t.TempDir()
	exe := filepath.Join(system, "foxsync")
	own := filepath.Join(home, "foxsync")
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(exe, "#!/bin/sh\n")
	if got := Own(exe, home); got != "" {
		t.Fatalf("no marker: %q", got)
	}
	write(filepath.Join(system, SystemMarker), "")
	if !Starter(exe) || Own(exe, home) != "" {
		t.Fatal("a starter without an own copy")
	}
	link := filepath.Join(t.TempDir(), "foxsync") // /usr/bin/foxsync
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	if !Starter(link) {
		t.Fatal("the link to a starter is a starter")
	}
	write(own, "#!/bin/sh\n")
	want := own
	if Elevated() {
		want = ""
	}
	if got := Own(link, home); got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	if got := Own(exe, system); got != "" {
		t.Fatalf("to itself: %q", got)
	}
	write(filepath.Join(home, SystemMarker), "")
	if got := Own(exe, home); got != "" {
		t.Fatalf("to another starter: %q", got)
	}
	os.Remove(filepath.Join(home, SystemMarker))
	t.Setenv(handedOver, "1")
	if got := Own(exe, home); got != "" {
		t.Fatalf("a second time: %q", got)
	}
}

// HandOver replaces the process, so it is run in a copy of this test program.
func TestHandOverHelper(t *testing.T) {
	own := os.Getenv("FOXSYNC_TEST_HANDOVER")
	if own == "" {
		return
	}
	_, ran, err := HandOver(own, []string{"sync", "a b"})
	t.Fatal(ran, err) // only reached when it did not start
}

func TestHandOverReplacesTheProcess(t *testing.T) {
	dir := t.TempDir()
	own := filepath.Join(dir, "foxsync")
	out := filepath.Join(dir, "out")
	os.WriteFile(own, []byte("#!/bin/sh\nprintf '%s|' $$ \"$@\" \"$FOXSYNC_HANDOVER\" > "+out+"\nexit 3\n"), 0o755)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHandOverHelper$")
	cmd.Env = append(os.Environ(), "FOXSYNC_TEST_HANDOVER="+own)
	err := cmd.Run()
	b, _ := os.ReadFile(out)
	// the same process: a signal sent to the starter reaches the person's foxsync
	if want := strconv.Itoa(cmd.Process.Pid) + "|sync|a b|1|"; string(b) != want || cmd.ProcessState.ExitCode() != 3 {
		t.Fatal(string(b), want, err)
	}
	if _, ran, err := HandOver(filepath.Join(dir, "missing"), nil); ran || err == nil {
		t.Fatal("a missing program ran")
	}
}
