package tray

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"foxsync/internal/clipboard"
	"foxsync/internal/textsafe"
	_ "image/png" // fyne.io/systray decodes the PNG icons with image.Decode
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"fyne.io/systray"
	"github.com/godbus/dbus/v5"

	"foxsync/internal/desktop"
	"foxsync/internal/health"
	"foxsync/internal/localui"
	"foxsync/internal/notify"
	"foxsync/internal/platform"
	"foxsync/internal/release"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
)

const watcherName = "org.kde.StatusNotifierWatcher"

type Options struct {
	St  *state.State
	Exe string // absolute path of the foxsync binary (runs `sync`, `gui`, `update`)
	// Version is the running agent version: an "update available" note counts only when it is newer.
	Version string
	// WatcherWait: how long to wait for a StatusNotifierWatcher at login (Plasma's panel may start after
	// the autostart entries). Default 45 s.
	WatcherWait time.Duration
	PollEvery   time.Duration // default 5 s
	Log         io.Writer
	// EnsureDaemon (nil = never) starts the background sync when it is not running (service.Ensure). The tray
	// calls it from its poll, at most once per EnsureEvery, the first time after EnsureEvery has passed since the
	// tray started (so a daemon that the login scheduler is still starting is not raced).
	EnsureDaemon func()
	EnsureEvery  time.Duration // default 5 minutes
	// EnsureNow also calls EnsureDaemon when the tray starts: where the tray is what starts foxsync at sign-in (Windows).
	EnsureNow bool
	// OnQuit (nil = the entry only removes the icon) stops the background sync; the entry then closes all of foxsync.
	OnQuit func()
	// EnsureDesktop (nil = never) puts the application-menu entry back when it is missing; called once at start.
	EnsureDesktop func()
}

// ErrNoTray means there is no system tray to show an icon in; callers exit quietly.
var ErrNoTray = errors.New("no StatusNotifierWatcher on the session bus")

// HasWatcher waits up to wait for the watcher to exist on the session bus. It never starts a bus.
func HasWatcher(ctx context.Context, wait time.Duration) (bool, error) {
	if runtime.GOOS == "windows" {
		return true, nil // the notification area always exists; no StatusNotifier involved
	}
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
	updating   bool

	restartFailed bool // checkBinary: the re-exec onto a replaced binary failed (tried once)

	health    health.Report // the last health check
	checkedAt time.Time

	unlock      func() // releases tray.lock (a relaunched tray needs it)
	started     time.Time
	lastEnsure  time.Time
	ensuring    bool
	relaunching bool
}

// UpdateOffer is what the tray's "Update available" entry shows: the version of a newer release the daemon found,
// and only while automatic installs are off (otherwise the daemon installs it itself). "" = no entry.
func UpdateOffer(st *state.State, running string) string {
	p := st.LoadPendingUpdate(running)
	if p == nil || st.EffectiveAutoUpdate(!p.PolicyOff).On {
		return ""
	}
	return p.Version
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
	unlock, err := o.St.InstanceLock("tray.lock", state.InstanceWait, nil)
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
	if o.EnsureEvery <= 0 {
		o.EnsureEvery = testknob.Millis("FOXSYNC_TEST_ENSURE_MS", 5*time.Minute)
	}
	r := &runner{o: o, unlock: unlock, started: time.Now()}
	if o.EnsureNow && o.EnsureDaemon != nil {
		go o.EnsureDaemon()
	}
	serve(ctx, o.St, o.PollEvery, func(done func()) { systray.Run(r.onReady, done) }, systray.Quit, func() {
		unlock()
		os.Exit(0)
	})
	return nil
}

// quitWait is how long a tray that was told to quit may take before the program ends without it.
var quitWait = 3 * time.Second

// serve runs the icon until it quits by itself, ctx ends or the stop file asks for it. The stop file is watched here and
// not by the menu: where there is no taskbar to put the icon in (a session without a desktop, a start before the taskbar)
// the library never says it is ready and never returns, and the tray must still close when asked: giveUp ends the
// program then. The icon stays on the calling thread, which its message loop needs.
func serve(ctx context.Context, st *state.State, every time.Duration, run func(done func()), quit, giveUp func()) {
	done := make(chan struct{})
	go func() {
		tk := time.NewTicker(every)
		defer tk.Stop()
		for stop := false; !stop; {
			select {
			case <-done:
				return
			case <-ctx.Done():
				stop = true
			case <-tk.C:
				stop = stopRequested(st)
			}
		}
		quit()
		select {
		case <-done:
		case <-time.After(quitWait):
			giveUp()
		}
	}()
	run(func() { close(done) })
}

func (r *runner) status() Status {
	r.mu.Lock()
	sy, lf := r.syncing, r.lastFailed
	r.mu.Unlock()
	s := Compute(r.o.St, time.Now(), sy, lf)
	// green only when every check of the health check is ok
	if s.Kind == KindOK || s.Kind == KindAttention {
		if time.Since(r.checkedAt) >= testknob.Millis("FOXSYNC_TEST_HEALTH_MS", 30*time.Second) {
			r.checkedAt = time.Now()
			r.health = health.Check(health.Env{St: r.o.St, Exe: r.o.Exe, Version: r.o.Version})
			go health.Tell(context.Background(), r.o.St, r.o.Version, r.health)
		}
		s = withHealth(s, r.health)
	}
	return s
}

// quitWords is the last menu entry: all of foxsync, or only the icon.
func quitWords(all bool) (title, tooltip string) {
	if all {
		return "Quit foxsync", "Close foxsync: nothing syncs until you open it again"
	}
	return "Quit tray", "Remove this icon (syncing keeps running)"
}

// addItem adds a menu entry that keeps one click while the tray is busy; systray itself drops a click nobody waits for.
func addItem(title, tooltip string) *systray.MenuItem {
	m := systray.AddMenuItem(title, tooltip)
	m.ClickedCh = make(chan struct{}, 1)
	return m
}

func (r *runner) onReady() {
	systray.SetTitle("foxsync")
	systray.SetOnTapped(r.openGUI)
	line := addItem("foxsync", "")
	line.Disable()
	systray.AddSeparator()
	open := addItem("Open foxsync", "Open the foxsync window in your browser")
	copyLink := addItem("Copy link to foxsync", "Copy a one-time address of the foxsync window, to open it in another browser")
	report := addItem("Report a problem", "Tell the server's administrator that something went wrong")
	syncNow := addItem("Sync now", "Sync every synced profile now")
	pause := addItem("Pause syncing", "Stop background syncing until resumed")
	install := addItem("Update available", "Install the new foxsync version")
	install.Hide()
	review := addItem("A synced profile was deleted — review", "A synced profile was deleted from the server; open foxsync to keep or trash its local copy")
	review.Hide()
	keyReview := addItem("An unconfirmed key was offered — review", "The server offered an encryption key this computer does not trust; open foxsync to compare its check code")
	keyReview.Hide()
	// computers waiting for this computer's key (a few slots; the GUI lists them all)
	var shares [3]*systray.MenuItem
	for i := range shares {
		shares[i] = addItem("Share key…", "Open foxsync's Computers page to share the encryption key")
		shares[i].Hide()
	}
	systray.AddSeparator()
	quit := addItem(quitWords(r.o.OnQuit != nil))

	var lastKind, lastLine, lastPause, lastOffer, lastWaiting string
	reviewShown, keyReviewShown := false, false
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
		offer := UpdateOffer(r.o.St, r.o.Version)
		r.mu.Lock()
		busy := r.updating
		r.mu.Unlock()
		if busy {
			offer = "..."
		}
		if force {
			lastOffer = "?"
		}
		if offer != lastOffer {
			switch {
			case offer == "":
				install.Hide()
			case busy:
				install.SetTitle("Updating foxsync…")
				install.Disable()
				install.Show()
			default:
				install.SetTitle("Update available (" + offer + ") — Install")
				install.Enable()
				install.Show()
			}
			lastOffer = offer
		}
		if has := len(r.o.St.Notices()) > 0; has != reviewShown || force {
			if has {
				review.Show()
			} else {
				review.Hide()
			}
			reviewShown = has
		}
		if has := len(r.o.St.PendingKeys(time.Now(), waitingMaxAge)) > 0; has != keyReviewShown || force {
			if has {
				keyReview.Show()
			} else {
				keyReview.Hide()
			}
			keyReviewShown = has
		}
		waiting := Waiting(r.o.St, time.Now())
		wkey := ""
		for _, w := range waiting {
			wkey += w.ID + "=" + w.Name + ";"
		}
		if force {
			lastWaiting = "?"
		}
		if wkey != lastWaiting {
			for i, it := range shares {
				if i < len(waiting) {
					it.SetTitle("Share key with " + waiting[i].Name + "…")
					it.Show()
				} else {
					it.Hide()
				}
			}
			lastWaiting = wkey
		}
		r.notifyWaiting(waiting)
		if r.o.St.TakeRejectedNotice() {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if _, err := notify.Send(ctx, "foxsync: this computer was removed from the account", "Nothing syncs here any more. Open foxsync to connect it again; its profiles stay.", 15*time.Second); err != nil {
					fmt.Fprintf(r.o.Log, "tray: no desktop notification: %v\n", err)
				}
			}()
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
	if f := r.o.EnsureDesktop; f != nil {
		go f()
	}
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
				r.checkBinary()
				r.maybeEnsure()
			case <-open.ClickedCh:
				r.openGUI()
			case <-copyLink.ClickedCh:
				r.copyGUILink()
			case <-report.ClickedCh:
				r.openGUIAt("/report")
			case <-syncNow.ClickedCh:
				r.syncNow()
			case <-install.ClickedCh:
				r.installUpdate()
			case <-review.ClickedCh:
				r.openGUI()
			case <-keyReview.ClickedCh:
				r.openGUIAt("/account")
			case <-shares[0].ClickedCh:
				r.openGUIAt("/devices")
			case <-shares[1].ClickedCh:
				r.openGUIAt("/devices")
			case <-shares[2].ClickedCh:
				r.openGUIAt("/devices")
			case <-pause.ClickedCh:
				_ = r.o.St.SetUserPaused(!r.o.St.UserPaused())
			case <-quit.ClickedCh:
				if r.o.OnQuit != nil {
					r.o.OnQuit()
				}
				systray.Quit()
				return
			}
			update(false)
		}
	}()
}

// installUpdate runs `foxsync update` (exactly the CLI command: signature, checksum, atomic replace, restart of the
// background service) and then restarts the tray itself in place with the new binary, so the icon, the menu and the
// version it runs never lag behind the installed one. On failure the entry stays and a notification says why.
func (r *runner) installUpdate() {
	r.mu.Lock()
	if r.updating {
		r.mu.Unlock()
		return
	}
	r.updating = true
	r.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, r.o.Exe, "update")
		platform.NoWindow(cmd)
		var so, se bytes.Buffer
		cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, &so, &se
		err := cmd.Run()
		if err == nil {
			fmt.Fprintf(r.o.Log, "tray: updated; restarting the tray with the new binary\n")
			nctx, ncancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _ = notify.Send(nctx, "foxsync: updated", "The new version is installed.", 6*time.Second)
			ncancel()
			notify.Settle() // on Windows the notification would end with this process
			if RestartSelf != nil {
				RestartSelf(r.o.Exe)
			}
			// re-exec failed or is not available: start a fresh tray process instead of leaving a stale one behind
			r.relaunch()
		} else {
			msg := strings.TrimSpace(se.String())
			if msg == "" {
				msg = err.Error()
			}
			fmt.Fprintf(r.o.Log, "tray: update failed: %s\n", msg)
			nctx, ncancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = notify.Send(nctx, "foxsync: update did not finish", oneLine(msg), 8*time.Second)
			ncancel()
		}
		r.mu.Lock()
		r.updating = false
		r.mu.Unlock()
	}()
}

func oneLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	s = strings.TrimSpace(l[len(l)-1])
	if len(s) > 240 {
		s = textsafe.Cut(s, 240) + "…"
	}
	return s
}

// checkBinary restarts the tray in place when the binary on disk was replaced by someone else (`foxsync update` in a
// terminal, the GUI's Install, a package reinstall), so the icon and menu never run an older version than the
// daemon. The tray's own Install restarts itself right away; this covers every other way.
func (r *runner) checkBinary() {
	r.mu.Lock()
	busy := r.updating
	r.mu.Unlock()
	if busy || r.restartFailed || RestartSelf == nil || !release.Replaced(r.o.Exe) {
		return
	}
	fmt.Fprintf(r.o.Log, "tray: the foxsync program file was replaced; restarting the tray with the new binary\n")
	RestartSelf(r.o.Exe)
	r.restartFailed = true // only reached when the re-exec failed: try the relaunch once, not every poll
	r.relaunch()
}

// maybeEnsure runs EnsureDaemon (in the background: it may call systemctl) at most once per EnsureEvery. The clock
// starts when the tray starts, so the first check comes EnsureEvery after login, after the scheduler had its turn.
func (r *runner) maybeEnsure() {
	f := r.o.EnsureDaemon
	if f == nil {
		return
	}
	r.mu.Lock()
	now := time.Now()
	ref := r.lastEnsure
	if ref.IsZero() {
		ref = r.started
	}
	if r.ensuring || now.Sub(ref) < r.o.EnsureEvery {
		r.mu.Unlock()
		return
	}
	r.ensuring, r.lastEnsure = true, now
	r.mu.Unlock()
	go func() {
		defer func() { r.mu.Lock(); r.ensuring = false; r.mu.Unlock() }()
		f()
	}()
}

// relaunch is the fallback when the in-place re-exec did not work: let go of the single-instance lock, start a
// fresh `foxsync tray` from the (new) program file in its own session, and quit this one. If the new process
// cannot be started the lock is taken back and the old tray stays, with a note in the log.
func (r *runner) relaunch() {
	r.mu.Lock()
	if r.relaunching {
		r.mu.Unlock()
		return
	}
	r.relaunching = true
	r.mu.Unlock()
	if r.unlock != nil {
		r.unlock()
	}
	cmd := exec.Command(r.o.Exe, "tray")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	platform.Detach(cmd)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(r.o.Log, "tray: could not restart itself (%v); quit the tray and start it again\n", err)
		if u, lerr := r.o.St.TryLock("tray.lock"); lerr == nil {
			r.unlock = u
		}
		r.mu.Lock()
		r.relaunching = false
		r.mu.Unlock()
		return
	}
	go func() { _ = cmd.Wait() }()
	fmt.Fprintf(r.o.Log, "tray: could not re-execute in place; started a new tray with the new binary\n")
	systray.Quit()
}

// RestartSelf replaces this process with the (new) binary at exe, same arguments and environment; the single
// instance lock is close-on-exec, so the new process takes it. Set by restart_linux.go; returns only on failure.
var RestartSelf func(exe string)

// notifyWaiting shows one desktop notification per waiting computer, ever (the ids already notified are kept in a
// file, so a tray restart does not repeat them; ids that stopped waiting are forgotten).
func (r *runner) notifyWaiting(waiting []state.WaitingDevice) {
	done := r.o.St.NotifiedWaiting()
	var keep []string
	var fresh []state.WaitingDevice
	for _, w := range waiting {
		keep = append(keep, w.ID)
		if !done[w.ID] {
			fresh = append(fresh, w)
		}
	}
	if len(fresh) == 0 && len(keep) == len(done) {
		return
	}
	_ = r.o.St.SetNotifiedWaiting(keep)
	for _, w := range fresh {
		w := w
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := notify.Send(ctx, "foxsync: a new computer is waiting", w.Name+" is approved but cannot read your profiles until you share the key. Use Share key in the foxsync menu.", 15*time.Second); err != nil {
				fmt.Fprintf(r.o.Log, "tray: no desktop notification: %v\n", err)
			}
		}()
	}
}

func (r *runner) openGUI() { r.openGUIAt("") }

// openGUIAt opens the local GUI (starting its server when needed) on a page, e.g. "/devices".
func (r *runner) openGUIAt(route string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := localui.EnsureServer(ctx, r.o.St, r.o.Exe); err != nil {
			fmt.Fprintf(r.o.Log, "tray: cannot start the GUI: %v\n", err)
			return
		}
		url, err := localui.LaunchURL(ctx, r.o.St, route)
		if err != nil {
			fmt.Fprintf(r.o.Log, "tray: cannot start the GUI: %v\n", err)
			return
		}
		if !localui.OpenBrowser(url) {
			fmt.Fprintln(r.o.Log, "tray: could not open a browser (no display or no xdg-open)")
		}
	}()
}

// copyGUILink is openGUIAt without the browser: it copies a one-time address valid for five minutes to the
// clipboard, to paste into another browser, and says so in a notification (with the address itself when copying
// is impossible).
func (r *runner) copyGUILink() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := localui.EnsureServer(ctx, r.o.St, r.o.Exe); err != nil {
			fmt.Fprintf(r.o.Log, "tray: cannot start the GUI: %v\n", err)
			return
		}
		url, err := localui.LaunchURLLong(ctx, r.o.St, "")
		if err != nil {
			fmt.Fprintf(r.o.Log, "tray: cannot start the GUI: %v\n", err)
			return
		}
		body := "Link copied: paste it into any browser on this computer. It works once, within 5 minutes."
		if err := clipboard.Copy(url); err != nil {
			fmt.Fprintf(r.o.Log, "tray: could not copy the link: %v\n", err)
			body = "The link could not be copied. Open this address in any browser on this computer; it works once, within 5 minutes: " + url
		}
		nctx, ncancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer ncancel()
		_, _ = notify.Send(nctx, "foxsync", body, 10*time.Second)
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
		platform.NoWindow(cmd) // on Windows a console window would flash for the whole sync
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
		msg = textsafe.Cut(msg, 240) + "…"
	}
	return "foxsync: sync did not finish", msg
}
