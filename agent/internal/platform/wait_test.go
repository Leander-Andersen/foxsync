package platform

import (
	"os"
	"strconv"
	"testing"
	"time"
)

func TestWaitForReExecParent(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == ReExecParentEnv {
				return v
			}
			return ""
		}
	}
	noSleep := func(time.Duration) {}
	if !WaitForReExecParent(env(""), func(int) bool { t.Fatal("must not look"); return true }, noSleep, time.Second) {
		t.Fatal("no variable: return at once")
	}
	// the parent is alive for three polls, then gone: the child proceeds
	calls := 0
	alive := func(pid int) bool {
		if pid != 4242 {
			t.Fatalf("polled pid %d", pid)
		}
		calls++
		return calls <= 3
	}
	if !WaitForReExecParent(env("4242"), alive, noSleep, 5*time.Second) || calls != 4 {
		t.Fatalf("waited %d polls", calls)
	}
	// a parent that never exits: give up after max instead of hanging
	if WaitForReExecParent(env("4242"), func(int) bool { return true }, noSleep, time.Second) {
		t.Fatal("must report that the parent is still alive")
	}
	// garbage or our own pid never blocks
	for _, v := range []string{"x", "0", "-3", strconv.Itoa(os.Getpid())} {
		if !WaitForReExecParent(env(v), func(int) bool { return true }, noSleep, time.Second) {
			t.Fatalf("%q must not block", v)
		}
	}
}
