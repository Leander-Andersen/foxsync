//go:build windows

package notify

import (
	"context"
	"runtime"
	"testing"
	"time"
)

// Works with and without a desktop: with one a notification appears, without one (SSH, a service) Send must say so
// quickly. Seeing it is for a person.
func TestSend(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	_, err := Send(ctx, "foxsync: test", "A notification with æøå and 🦊.", time.Second)
	t.Logf("Send: %v after %v", err, time.Since(start))
	if ctx.Err() != nil {
		t.Fatal("Send hung")
	}
	Settle()
}

func TestSendCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Send(ctx, "a", "b", 0); err == nil {
		t.Fatal("no error")
	}
}

// The window and the icons need no taskbar.
func TestWindowAndIcon(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for range 2 { // the class is registered only once
		wnd, err := newWindow()
		if err != nil {
			t.Fatal(err)
		}
		pDestroyWindow.Call(wnd)
	}
	for _, metric := range []uintptr{49, 11} {
		h, err := loadIcon(metric)
		if err != nil {
			t.Fatal(err)
		}
		pDestroyIcon.Call(h)
	}
}
