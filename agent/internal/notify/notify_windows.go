//go:build windows

// Package notify shows a desktop notification: on Windows through Shell_NotifyIconW (DESIGN section 90).
package notify

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"foxsync/internal/desktop"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	pShellNotifyIcon        = shell32.NewProc("Shell_NotifyIconW")
	pFindWindow             = user32.NewProc("FindWindowW")
	pRegisterClass          = user32.NewProc("RegisterClassExW")
	pCreateWindowEx         = user32.NewProc("CreateWindowExW")
	pDestroyWindow          = user32.NewProc("DestroyWindow")
	pDefWindowProc          = user32.NewProc("DefWindowProcW")
	pGetMessage             = user32.NewProc("GetMessageW")
	pDispatchMessage        = user32.NewProc("DispatchMessageW")
	pSetTimer               = user32.NewProc("SetTimer")
	pGetSystemMetrics       = user32.NewProc("GetSystemMetrics")
	pCreateIconFromResource = user32.NewProc("CreateIconFromResourceEx")
	pDestroyIcon            = user32.NewProc("DestroyIcon")
	pGetModuleHandle        = kernel32.NewProc("GetModuleHandleW")
)

const (
	nimAdd    = 0
	nimModify = 1
	nimDelete = 2

	callbackMessage   = 0x0400 + 1 // WM_USER + 1
	ninBalloonTimeout = 0x0400 + 4
	ninBalloonClick   = 0x0400 + 5

	// holdAtLeast is how long the icon stays when Windows does not say that the notification is gone: removing the
	// icon takes the notification with it.
	holdAtLeast = 30 * time.Second
	// settleTime is how long Settle keeps a fresh notification alive.
	settleTime = 5 * time.Second
)

var (
	nextID    atomic.Uint32
	lastShown atomic.Int64 // UnixNano
	closed    sync.Map     // window handle -> *atomic.Bool, set when Windows reports the notification as gone

	classOnce sync.Once
	classErr  error
	className = windows.StringToUTF16Ptr("foxsyncNotification")
)

type wndClassEx struct {
	Size, Style                        uint32
	WndProc                            uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	IconSm                             uintptr
}

type winMsg struct {
	Wnd            uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	X, Y           int32
	Private        uint32
}

func wndProc(wnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	if message == callbackMessage {
		if e := uint32(lParam); e == ninBalloonTimeout || e == ninBalloonClick {
			if f, ok := closed.Load(wnd); ok {
				f.(*atomic.Bool).Store(true)
			}
		}
		return 0
	}
	r, _, _ := pDefWindowProc.Call(wnd, uintptr(message), wParam, lParam)
	return r
}

// newWindow makes the hidden window the icon belongs to. The calling goroutine must be locked to its thread.
func newWindow() (uintptr, error) {
	instance, _, _ := pGetModuleHandle.Call(0)
	classOnce.Do(func() {
		c := wndClassEx{WndProc: windows.NewCallback(wndProc), Instance: instance, ClassName: className}
		c.Size = uint32(unsafe.Sizeof(c))
		if r, _, err := pRegisterClass.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			classErr = fmt.Errorf("RegisterClassEx: %w", err)
		}
	})
	if classErr != nil {
		return 0, classErr
	}
	name := windows.StringToUTF16Ptr(appName)
	wnd, _, err := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(name)),
		0, 0, 0, 0, 0, 0, 0, instance, 0)
	if wnd == 0 {
		return 0, fmt.Errorf("CreateWindowEx: %w", err)
	}
	return wnd, nil
}

// loadIcon makes an icon of the size the system metric says, from foxsync's own PNG.
func loadIcon(metric uintptr) (uintptr, error) {
	png := desktop.AppIcon()
	if len(png) == 0 {
		return 0, errors.New("no icon")
	}
	size, _, _ := pGetSystemMetrics.Call(metric)
	h, _, err := pCreateIconFromResource.Call(uintptr(unsafe.Pointer(&png[0])), uintptr(len(png)), 1, 0x00030000, size, size, 0)
	if h == 0 {
		return 0, fmt.Errorf("CreateIconFromResourceEx: %w", err)
	}
	return h, nil
}

func shellNotify(message uintptr, d *notifyIconData) bool {
	d.Size = uint32(unsafe.Sizeof(*d))
	r, _, _ := pShellNotifyIcon.Call(message, uintptr(unsafe.Pointer(d)))
	return r != 0
}

// Send shows summary and body (plain text) as a notification and returns 0 (there is no id to give here). It puts
// an icon of its own in the notification area for as long as the notification is up. It returns once Windows has
// taken the notification; the icon is removed later, in the background. timeout only lengthens the time the icon may
// stay: Windows decides how long a notification is shown.
func Send(ctx context.Context, summary, body string, timeout time.Duration) (uint32, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	// no taskbar: a service, an SSH login, or a session that is not up yet. Nobody would see anything.
	taskbar := windows.StringToUTF16Ptr("Shell_TrayWnd")
	if r, _, _ := pFindWindow.Call(uintptr(unsafe.Pointer(taskbar)), 0); r == 0 {
		return 0, errors.New("no notification area (no desktop session)")
	}
	done := make(chan error, 1)
	go show(ctx, summary, body, max(timeout, holdAtLeast), done)
	select {
	case err := <-done:
		return 0, err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// show owns the window and the icon from start to end, on one thread. It reports on done once the notification is
// handed over (or could not be), then waits until it is gone and cleans up.
func show(ctx context.Context, summary, body string, hold time.Duration, done chan<- error) {
	runtime.LockOSThread() // never unlocked: the thread ends with the goroutine
	wnd, err := newWindow()
	if err != nil {
		done <- err
		return
	}
	defer pDestroyWindow.Call(wnd)
	small, err := loadIcon(49) // SM_CXSMICON
	if err != nil {
		done <- err
		return
	}
	defer pDestroyIcon.Call(small)
	large, err := loadIcon(11) // SM_CXICON
	if err != nil {
		done <- err
		return
	}
	defer pDestroyIcon.Call(large)

	gone := new(atomic.Bool)
	closed.Store(wnd, gone)
	defer closed.Delete(wnd)
	d := newIconData(wnd, nextID.Add(1), callbackMessage, small)
	if !shellNotify(nimAdd, &d) {
		done <- errors.New("Shell_NotifyIcon: could not add the icon")
		return
	}
	defer shellNotify(nimDelete, &d)
	if ctx.Err() != nil { // the caller has given up
		done <- ctx.Err()
		return
	}
	b := d.withBalloon(summary, body, large)
	if !shellNotify(nimModify, &b) {
		done <- errors.New("Shell_NotifyIcon: could not show the notification")
		return
	}
	lastShown.Store(time.Now().UnixNano())
	// the timer wakes GetMessage so that gone and the deadline are looked at
	if r, _, err := pSetTimer.Call(wnd, 1, 250, 0); r == 0 {
		done <- fmt.Errorf("SetTimer: %w", err)
		return
	}
	done <- nil
	var m winMsg
	for end := time.Now().Add(hold); !gone.Load() && time.Now().Before(end); {
		if r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) <= 0 {
			return
		}
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// Settle waits until the last notification has been up for a few seconds. Call it before the process ends on
// purpose right after a Send: the notification goes away with the process.
func Settle() {
	if at := lastShown.Load(); at != 0 {
		time.Sleep(time.Until(time.Unix(0, at).Add(settleTime)))
	}
}
