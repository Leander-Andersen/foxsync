package state

import (
	"errors"
	"testing"
	"time"
)

// Another program looks for an instant whether the lock is free, or the old process has not quite let go of it: the one
// that starts must not take that for a running one. One that is really held still says so.
func TestInstanceLockOutlastsAShortHold(t *testing.T) {
	s := testState(t)
	hold, err := s.TryLock("daemon.lock")
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, hold)
	unlock, err := s.InstanceLock("daemon.lock", 10*time.Second, nil)
	if err != nil {
		t.Fatal("gave up:", err)
	}
	defer unlock()
	if _, err := s.InstanceLock("daemon.lock", 100*time.Millisecond, nil); !errors.Is(err, ErrLocked) {
		t.Fatal("held, but:", err)
	}
}
