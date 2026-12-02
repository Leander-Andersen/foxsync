package state

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestLockProfileSerialisesAndTellsWaiter(t *testing.T) {
	s := testState(t)
	un, err := s.LockProfile("p@1", time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	// another profile is independent
	if u2, err := s.LockProfile("p@2", 0, nil); err != nil {
		t.Fatal(err)
	} else {
		u2()
	}
	if _, err := s.LockProfile("p@1", 100*time.Millisecond, nil); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock: %v", err)
	}
	told := make(chan struct{}, 1)
	go func() { time.Sleep(300 * time.Millisecond); un() }()
	t0 := time.Now()
	u3, err := s.LockProfile("p@1", 5*time.Second, func() { told <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer u3()
	select {
	case <-told:
	default:
		t.Error("waiter was not told it is waiting")
	}
	if time.Since(t0) < 250*time.Millisecond {
		t.Error("did not wait for the holder")
	}
}

func TestConcurrentBaseUpdatesAreNotLost(t *testing.T) {
	s := testState(t)
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := s.SetBase(fmt.Sprintf("p%d", i), "common", fmt.Sprintf("s%d", i)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	for i := 0; i < 40; i++ {
		if b, _ := s.Base(fmt.Sprintf("p%d", i), "common"); b != fmt.Sprintf("s%d", i) {
			t.Fatalf("lost update for p%d: %q", i, b)
		}
	}
}
