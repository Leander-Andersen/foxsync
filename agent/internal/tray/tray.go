package tray

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	_ "image/png" // fyne.io/systray decodes the PNG icons with image.Decode
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"fyne.io/systray"
	"github.com/godbus/dbus/v5"

	"foxsync/internal/desktop"
	"foxsync/internal/localui"
	"foxsync/internal/notify"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
)

const watcherName = "org.kde.StatusNotifierWatcher"

type Options struct {
	St  *state.State
	Exe string // absolute path of the foxsync binary (runs `sync`, `gui`)
	// WatcherWait: how long to wait for a StatusNotifierWatcher at login (Plasma's panel may start after
	// the autostart entries). Default 45 s.
	WatcherWait time.Duration
	PollEvery   time.Duration // default 5 s
	Log         io.Writer
}

// ErrNoTray means there is no system tray to show an icon in; callers exit quietly.
var ErrNoTray = errors.New("no StatusNotifierWatcher on the session bus")

// HasWatcher waits up to wait for the watcher to exist on the session bus. It never starts a bus.
func HasWatcher(ctx context.Context, wait time.Duration) (bool, error) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		// godbus would try to autolaunch a bus; only use the standard per-user socket
		if rd := os.Getenv("XDG_RUNTIME_DIR"); rd == "" {
			return false, errors.New("no session bus (DBUS_SESSION_BUS_ADDRESS and XDG_RUNTIME_DIR are unset)")
		} else if _, err := os.Stat(rd + "/bus"); err != nil {
			return false, errors.New("no session bus")
		}
	}
	conn, err := dbus.SessionBus()
	if err != nil {
		return false, err
	}
	end := time.Now().Add(wait)
	for {
		var has bool
		if err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, watcherName).Store(&has); err == nil && has {
			return true, nil
		}
		if time.Now().After(end) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

type runner struct {
	o Options

	mu         sync.Mutex
	syncing    bool
	lastFailed bool
}

// Run shows the tray until ctx is done or "Quit tray" is chosen. It returns ErrNoTray (after waiting
// o.WatcherWait) when no tray exists, and nil when another tray process already runs.
func Run(ctx context.Context, o Options) error {
	if o.Log == nil {
		o.Log = io.Discard
	}
	if o.PollEvery <= 0 {
		o.PollEvery = testknob.Millis("FOXSYNC_TEST_TRAY_POLL_MS", 5*time.Second)
	}
	if o.WatcherWait == 0 {
		o.WatcherWait = 45 * time.Second
	}
	unlock, err := o.St.TryLock("tray.lock")
	if err != nil {
		if errors.Is(err, state.ErrLocked) {
			return nil // already running
		}
		return err
	}
	defer unlock()
	ok, err := HasWatcher(ctx, o.WatcherWait)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNoTray, err)
	}
	if !ok {
		return ErrNoTray
	}
	r := &runner{o: o}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			systray.Quit()
		case <-done:
		}
	}()
	systray.Run(r.onReady, func() { close(done) })
	return nil
}

func (r *runner) status() Status {
	r.mu.Lock()
	sy, lf := r.syncing, r.lastFailed
	r.mu.Unlock()
	return Compute(r.o.St, time.Now(), sy, lf)
}

func (r *runner) onReady() {
	systray.SetTitle("foxsync")
	systray.SetOnTapped(r.openGUI)
	line := systray.AddMenuItem("foxsync", "")
	line.Disable()
	systray.AddSeparator()
	open := systray.AddMenuItem("Open foxsync", "Open the foxsync window in your browser")
	syncNow := systray.AddMenuItem("Sync now", "Sync every linked profile now")
	pause := systray.AddMenuItem("Pause syncing", "Stop background syncing until resumed")
	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit tray", "Remove this icon (syncing keeps running)")

	var lastKind, lastLine, lastPause string
	var umu sync.Mutex
	update := func(force bool) {
		umu.Lock()
		defer umu.Unlock()
		s := r.status()
		if force {
			lastKind, lastLine = "", ""
		}
		if s.Kind != lastKind {
			systray.SetIcon(desktop.TrayIcon(s.Kind))
			lastKind = s.Kind
		}
		if s.Line != lastLine {
			line.SetTitle(s.Line)
			systray.SetTitle("foxsync: " + s.Line)
			lastLine = s.Line
		}
		p := "Pause syncing"
		if r.o.St.UserPaused() {
			p = "Resume syncing"
		}
		if p != lastPause {
			pause.SetTitle(p)
			lastPause = p
		}
		if s.Kind == KindSyncing || s.Kind == KindSetup {
			syncNow.Disable()
		} else {
			syncNow.Enable()
		}
		if s.Kind == KindSetup {
			pause.Disable()
		} else {
			pause.Enable()
		}
	}
	update(false)
	// fyne.io/systray exports the item's properties concurrently with onReady and can drop a SetIcon /
	// SetTitle made in that window; send them again a few times right after the start
	go func() {
		for _, d := range []time.Duration{400 * time.Millisecond, 1500 * time.Millisecond, 4 * time.Second} {
			time.Sleep(d)
			update(true)
		}
	}()
	go func() {
		tk := time.NewTicker(r.o.PollEvery)
		defer tk.Stop()
		for {
			select {
			case <-tk.C:
			case <-open.ClickedCh:
				r.openGUI()
			case <-syncNow.ClickedCh:
				r.syncNow()
			case <-pause.ClickedCh:
				_ = r.o.St.SetUserPaused(!r.o.St.UserPaused())
			case <-quit.ClickedCh:
				systray.Quit()
				return
			}
			update(false)
		}
	}()
}

func (r *runner) openGUI() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		url, err := localui.EnsureServer(ctx, r.o.St, r.o.Exe)
		if err != nil {
			fmt.Fprintf(r.o.Log, "tray: cannot start the GUI: %v\n", err)
			return
		}
		if !localui.OpenBrowser(url) {
			fmt.Fprintln(r.o.Log, "tray: could not open a browser (no display or no xdg-open)")
		}
	}()
}

// syncNow runs `foxsync sync` (every linked profile, exactly the CLI command) in the background. While it runs
// the icon shows "Syncing…"; afterwards the status line says "Synced hh:mm" (or the error) and a desktop
// notification reports the result. Only this user-triggered sync notifies, never the daemon's own cycles.
func (r *runner) syncNow() {
	r.mu.Lock()
	if r.syncing {
		r.mu.Unlock()
		return
	}
	r.syncing = true
	r.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, r.o.Exe, "sync")
		var so, se bytes.Buffer
		cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, &so, &se
		err := cmd.Run()
		r.mu.Lock()
		r.syncing = false
		r.lastFailed = err != nil
		r.mu.Unlock()
		if err != nil {
			fmt.Fprintf(r.o.Log, "tray: sync now: %v\n", err)
		}
		title, body := Report(so.String(), se.String(), err, time.Now())
		nctx, ncancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer ncancel()
		if _, nerr := notify.Send(nctx, title, body, 8*time.Second); nerr != nil {
			fmt.Fprintf(r.o.Log, "tray: no desktop notification: %v\n", nerr)
		}
	}()
}

// Report turns the output of a finished `foxsync sync` into a notification title and body.
func Report(stdout, stderr string, err error, now time.Time) (title, body string) {
	if err == nil {
		sum := ""
		for _, l := range strings.Split(stdout, "\n") {
			if rest, ok := strings.CutPrefix(l, "summary: "); ok {
				sum = rest
			}
		}
		if sum == "" {
			sum = "done"
		}
		return "foxsync: synced " + now.Format("15:04"), sum
	}
	msg := ""
	for _, l := range strings.Split(strings.TrimSpace(stderr), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			msg = l
		}
	}
	if msg == "" {
		msg = err.Error()
	}
	if len(msg) > 240 {
		msg = msg[:240] + "…"
	}
	return "foxsync: sync did not finish", msg
}
