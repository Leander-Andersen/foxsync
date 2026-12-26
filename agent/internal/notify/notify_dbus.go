//go:build !windows

// Package notify shows a desktop notification through org.freedesktop.Notifications on the session bus,
// in pure Go (godbus, no cgo, no notify-send). It never starts a bus: without a session bus it returns an
// error and the caller just skips the notification.
package notify

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/godbus/dbus/v5"

	"foxsync/internal/textsafe"
)

const (
	dest = "org.freedesktop.Notifications"
	path = "/org/freedesktop/Notifications"
)

// Send shows summary and body (plain text) as a notification and returns its id. timeout 0 = the server's default.
func Send(ctx context.Context, summary, body string, timeout time.Duration) (uint32, error) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		// godbus would try to autolaunch a bus; only use the standard per-user socket
		rd := os.Getenv("XDG_RUNTIME_DIR")
		if rd == "" {
			return 0, errors.New("no session bus")
		}
		if _, err := os.Stat(rd + "/bus"); err != nil {
			return 0, errors.New("no session bus")
		}
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	ms := int32(-1)
	if timeout > 0 {
		ms = int32(timeout / time.Millisecond)
	}
	var id uint32
	call := conn.Object(dest, path).CallWithContext(ctx, dest+".Notify", 0,
		"foxsync", uint32(0), "foxsync", textsafe.Markup(summary), textsafe.Markup(body), []string{}, map[string]dbus.Variant{"category": dbus.MakeVariant("network.transfer")}, ms)
	if call.Err != nil {
		return 0, call.Err
	}
	if err := call.Store(&id); err != nil {
		return 0, err
	}
	return id, nil
}
