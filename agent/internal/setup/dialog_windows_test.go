package setup

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procSendMessage = user32.NewProc("SendMessageW")

// drive shows the window and runs steps against it from another thread, as clicks and typing would.
func drive(t *testing.T, w Window, a Actions, steps func(hwnd uintptr, read func(int) string)) {
	t.Helper()
	shown := make(chan uintptr, 1)
	windowShown = func(h uintptr) { shown <- h }
	defer func() { windowShown = nil }()
	closed := make(chan error, 1)
	go func() { closed <- Show(w, a) }()
	var hwnd uintptr
	select {
	case hwnd = <-shown:
	case err := <-closed:
		t.Fatal("no window:", err)
	case <-time.After(10 * time.Second):
		t.Fatal("no window")
	}
	read := func(id int) string {
		buf := make([]uint16, 500)
		h, _, _ := procGetItem.Call(hwnd, uintptr(id))
		const getText = 0x000D
		n, _, _ := procSendMessage.Call(h, getText, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])))
		return windows.UTF16ToString(buf[:n])
	}
	steps(hwnd, read)
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the window did not close")
	}
}

func click(hwnd uintptr, id int) { _, _, _ = procSendMessage.Call(hwnd, wmCommand, uintptr(id), 0) }

func typeAddress(hwnd uintptr, s string) {
	p, _ := windows.UTF16PtrFromString(s)
	_, _, _ = procSetItemText.Call(hwnd, idAddress, uintptr(unsafe.Pointer(p)))
}

func eventually(t *testing.T, what func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !what(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("did not happen")
		}
	}
}

func TestWindowInstallsFromWhatItShowsAndSaysWhatWentWrong(t *testing.T) {
	var asked []string
	fail := true
	a := Actions{Install: func(_ context.Context, origin string, log func(string)) error {
		asked = append(asked, origin)
		log("Downloading")
		if fail {
			fail = false
			return errors.New("fetch manifest: HTTP 404")
		}
		return nil
	}}
	drive(t, NewWindow(Situation{FileName: "https://a.example.org"}), a, func(h uintptr, read func(int) string) {
		if got := read(idAddress); got != "a.example.org" {
			t.Errorf("address %q", got)
		}
		if got := read(idInstall); got != "Install" {
			t.Errorf("button %q", got)
		}
		typeAddress(h, "nonsense")
		click(h, idInstall)
		eventually(t, func() bool { return read(idProgress) != "" })
		typeAddress(h, "B.example.org")
		click(h, idInstall)
		eventually(t, func() bool {
			return read(idProgress) == "b.example.org did not answer like a foxsync server. Check the address."
		})
		click(h, idInstall) // works the second time: the window closes
	})
	if len(asked) != 2 || asked[0] != "https://b.example.org" || asked[1] != asked[0] {
		t.Errorf("asked %q", asked)
	}
}

func TestWindowCancelStopsAndWaits(t *testing.T) {
	stopped := false
	started := make(chan struct{})
	a := Actions{Install: func(ctx context.Context, _ string, _ func(string)) error {
		close(started)
		<-ctx.Done()
		stopped = true
		return ctx.Err()
	}}
	drive(t, NewWindow(Situation{FileName: "https://a.example.org"}), a, func(h uintptr, _ func(int) string) {
		click(h, idInstall)
		<-started
		click(h, idCancel)
	})
	if !stopped {
		t.Error("closed before the installation ended")
	}
}

func TestWindowOfAnotherServerOnlyOpens(t *testing.T) {
	opened := false
	a := Actions{Open: func() error { opened = true; return nil }}
	w := NewWindow(Situation{Connected: "https://a.example.org", Installed: true, FileName: "https://b.example.org"})
	drive(t, w, a, func(h uintptr, read func(int) string) {
		if read(idInstall) != "" || read(idOpen) != "Open" || read(idCancel) != "Close" {
			t.Errorf("buttons %q %q %q", read(idInstall), read(idOpen), read(idCancel))
		}
		click(h, idOpen)
	})
	if !opened {
		t.Error("not opened")
	}
}

// A window opened by a link: Enter is Cancel, so that keys pressed for the browser's own question install nothing.
func TestEnterOnALinkWindowCancels(t *testing.T) {
	installed := false
	a := Actions{Install: func(context.Context, string, func(string)) error { installed = true; return nil }}
	drive(t, NewWindow(Situation{Link: "https://a.example.org"}), a, func(h uintptr, read func(int) string) {
		const getDefID, keyDown, enter = 0x0400, 0x0100, 0x0D
		if r, _, _ := procSendMessage.Call(h, getDefID, 0, 0); r&0xffff != idCancel {
			t.Errorf("the default button is %d", r&0xffff)
		}
		if got := read(idDomain); !strings.Contains(got, "example.org") {
			t.Errorf("domain %q", got)
		}
		_, _, _ = procPostMessage.Call(h, keyDown, enter, 0)
	})
	if installed {
		t.Fatal("Enter installed")
	}
}

// A notice stays on the screen and the window offers only Close.
func TestWindowKeepsANotice(t *testing.T) {
	a := Actions{Install: func(context.Context, string, func(string)) error { return Notice("Start it from the Start menu.") }}
	drive(t, NewWindow(Situation{FileName: "https://a.example.org"}), a, func(h uintptr, read func(int) string) {
		click(h, idInstall)
		eventually(t, func() bool { return read(idProgress) == "Start it from the Start menu." && read(idCancel) == "Close" })
		click(h, idCancel)
	})
}
