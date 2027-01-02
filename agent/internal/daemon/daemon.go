// Package daemon runs the background sync: it watches every linked profile's in-use state, pushes
// while the browser runs, does a final merge+push and then applies remote changes when it exits,
// polls the server while the browser is closed, and guards against the other browser family
// opening a linked profile. Logs are structured key=value lines holding ids, counts and statuses,
// never profile content or pref values; of what was uploaded they hold the names only (files, settings, add-on ids;
// DESIGN section 80).
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/diag"
	"foxsync/internal/discover"
	"foxsync/internal/engine"
	"foxsync/internal/extcompat"
	"foxsync/internal/policy"
	"foxsync/internal/release"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
	"foxsync/internal/textsafe"
)

type Options struct {
	// PushEvery / PollEvery are explicit overrides (command-line flags). Zero = use the account setting from the
	// web app, then config.json, then the built-in default (state.EffectiveIntervals), re-read live.
	PushEvery time.Duration // push interval while the browser runs (default 10 min)
	PollEvery time.Duration // remote head poll (default 3 min)
	// RequestEvery: how often the sync request and the account settings are fetched (default 60 s).
	RequestEvery     time.Duration
	ClosedCheckEvery time.Duration // local-change check of a closed profile (default 30 min)
	Tick             time.Duration // in-use polling fallback (default 5 s; 30 s when inotify works, see tickEvery)
	Log              io.Writer
	tickDefault      bool // Tick was not set explicitly
	// Notify shows a desktop notification; nil = use notify-send when present.
	Notify func(summary, body string)
	// NotifyAt is Notify for a notification that opens the GUI on a page (route like "/profile/<id>") when it is
	// clicked; nil = Notify without the action.
	NotifyAt func(summary, body, route string)
	// OpenEngine builds the engine (default engine.Open); replaced in tests.
	OpenEngine func(ctx context.Context) (*engine.Engine, error)

	// Self-update. AutoUpdate (nil = off, e.g. a dev build) checks the signed release and installs a
	// newer one; it returns whether the binary was replaced. It runs at most once per UpdateEvery
	// (default 24h, remembered across restarts) and only while the server policy allows it
	// (policy.auto_update, default true). Restart then restarts the service or re-executes.
	Version string
	// Exe is the path this program was started from, for the health check ("" = the running executable).
	Exe         string
	UpdateEvery time.Duration
	AutoUpdate  func(ctx context.Context) (updated bool, detail string, err error)
	// CheckUpdate only looks (cheap): the latest published version and whether it is newer. Used while automatic
	// installs are off, so the GUI / tray / status can offer "Update available - Install" (DESIGN section 22).
	CheckUpdate func(ctx context.Context) (latest string, newer bool, err error)
	Restart     func(log func(msg string, kv ...any))
	// BinaryReplaced (nil = never) says whether the executable on disk is no longer the running image (someone ran
	// `foxsync update`, the GUI's or the tray's Install, --rollback, or a rebuild). It is asked on every tick,
	// between two units of work; when true the daemon calls Restart, so a daemon that systemd does not manage
	// (cron / autostart) picks up a manually installed version too.
	BinaryReplaced func() bool
	// StopRequested (nil = never) says whether the daemon was asked to exit (uninstall-service on Windows, where no
	// signal reaches it); StopSoft is how long the work in hand may take to finish then.
	StopRequested func() bool
	StopSoft      time.Duration
}

func (o *Options) defaults() {
	if o.RequestEvery <= 0 {
		o.RequestEvery = testknob.Millis("FOXSYNC_TEST_REQUEST_MS", 60*time.Second)
	}
	if o.ClosedCheckEvery <= 0 {
		o.ClosedCheckEvery = 30 * time.Minute
	}
	if o.Tick <= 0 {
		o.Tick = 5 * time.Second
		o.tickDefault = true
	}
	if o.UpdateEvery <= 0 {
		o.UpdateEvery = testknob.Millis("FOXSYNC_TEST_UPDATE_MS", 24*time.Hour)
	}
	if o.Log == nil {
		o.Log = os.Stderr
	}
}

type watch struct {
	known, open                     bool
	lastPush, lastPoll, lastClosed  time.Time
	backoff                         time.Duration
	nextTry                         time.Time
	notified                        string // remote head combination a notification was shown for
	warnedUnsynced, warnedGuardHold bool
	warnedDeleted                   bool // logged that the logical profile is gone from the server
	warnedNoKey                     bool // logged that this device lacks the profile's key
}

type Daemon struct {
	St  *state.State
	Opt Options

	busy atomic.Bool // profile work or an update is in hand

	diagBusy atomic.Bool // a diagnostics request is under way
	diagWait sync.WaitGroup

	mu  sync.Mutex // serialises log writes
	ws  map[string]*watch
	eng *engine.Engine
	// engineAt is when the engine was built (policy refresh)
	engineAt  time.Time
	engDevice string // the device d.eng was opened for
	notReady  bool

	keysAt         time.Time // last key refresh from the server
	lastKeyErr     string
	disabledUntil  time.Time // account disabled: no work until then
	disabledLogged bool
	quotaUntil     time.Time    // 0.8.0: a quota refusal holds all work until then
	quotaMsg       string       // the refusal last logged (log once per change)
	wallNow        func() int64 // the wall clock in unix nanoseconds; replaced in tests
	tooOldUntil    time.Time    // 426 agent_too_old: uploads rest until then (cleared by a push that went through)
	tooOldLogged   bool
	updateNow      bool      // set by setTooOld: the next maybeUpdate checks for an update regardless of the daily stamp
	updateRetry    time.Time // when a check that failed on the way to the server is tried again (zero: only at the daily check)
	updateFails    int       // how many in a row, for the growing wait

	pushEvery, pollEvery time.Duration // effective intervals (flag > web setting > config > default)
	cfgAt                time.Time     // last sync-config fetch
	cfgErr               string
	seenSettings         state.SyncSettingsCache // last settings this daemon saw on the server

	trashAt         time.Time // last look at the trash retention
	pickersAt       time.Time
	switcherAt      time.Time       // last EnsureSwitcher pass
	unregNotified   map[string]bool // folders already notified about as missing from the browser's list
	awaitAt         time.Time       // last "which computers wait for my key" question to the server
	awaitLogged     string          // the waiting set last logged
	keyOfferLogged  string          // the unconfirmed keys last logged (DESIGN section 31)
	primaryLogged   string          // the primary key note last logged
	restartAt       time.Time       // last time a restart onto a replaced binary was requested
	updateOffLogged bool
	autoSeen        bool // autoPrev is valid
	autoPrev        bool // the effective "install updates automatically" at the last look
	pendingLogged   string
	targetKey       string    // the server's update target (and roll back flag) at the last look: a change triggers a check at once
	exeStamp        string    // size+mtime of this program's file at start: a change means it was replaced (updated)
	dirty           bool      // something changed since the last variant report
	reportedAt      time.Time // last variant report
	hardwareFailed  time.Time
	bases           basesReporter
	healthAt        time.Time // last health check
}

func New(st *state.State, o Options) *Daemon {
	o.defaults()
	return &Daemon{St: st, Opt: o, ws: map[string]*watch{}, exeStamp: exeStamp()}
}

func (d *Daemon) log(level, msg string, kv ...any) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "ts=%s level=%s msg=%q", time.Now().UTC().Format(time.RFC3339), level, msg)
	for i := 0; i+1 < len(kv); i += 2 {
		v := fmt.Sprint(kv[i+1])
		if len(v) > 200 {
			v = textsafe.Cut(v, 200)
		}
		fmt.Fprintf(&sb, " %v=%q", kv[i], v)
	}
	sb.WriteByte('\n')
	d.mu.Lock()
	_, _ = io.WriteString(d.Opt.Log, sb.String())
	d.mu.Unlock()
}

func (d *Daemon) notify(summary, body string) {
	if d.Opt.Notify != nil {
		d.Opt.Notify(summary, body)
		return
	}
	p, err := exec.LookPath("notify-send")
	if err != nil {
		return
	}
	_ = exec.Command(p, "-a", "foxsync", "--", textsafe.Markup(summary), textsafe.Markup(body)).Start()
}

// notifyAt is notify for a notification that leads to a page of the GUI (the same go= route the tray uses).
func (d *Daemon) notifyAt(summary, body, route string) {
	if d.Opt.NotifyAt != nil {
		d.Opt.NotifyAt(summary, body, route)
		return
	}
	d.notify(summary, body)
}

// watchStop ends Run when StopRequested: at once while nothing is in hand, else after the work in hand, which is
// cancelled when it takes longer than StopSoft. The returned channel closes on the request.
func (d *Daemon) watchStop(ctx context.Context, cancel context.CancelFunc) <-chan struct{} {
	stopping := make(chan struct{})
	if d.Opt.StopRequested == nil {
		return stopping
	}
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for !d.Opt.StopRequested() {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
		close(stopping)
		for end := time.Now().Add(d.Opt.StopSoft); d.busy.Load() && time.Now().Before(end) && ctx.Err() == nil; {
			<-t.C
		}
		cancel()
	}()
	return stopping
}

func closed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// Run loops until ctx is cancelled (SIGTERM). The caller holds the single-instance lock.
func (d *Daemon) Run(ctx context.Context) error {
	defer d.diagWait.Wait() // runs after cancel
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopping := d.watchStop(ctx, cancel)
	d.pushEvery, d.pollEvery = state.DefaultPushEvery, state.DefaultPollEvery
	d.applyIntervals(nil)
	d.log("info", "daemon started", "version", d.Opt.Version, "push_every", d.pushEvery, "poll_every", d.pollEvery, "tick", d.Opt.Tick)
	wake := make(chan struct{}, 1)
	ino := newWatcher(wake)
	defer ino.Close()
	if ino.ok() {
		d.log("info", "watching profile locks with "+watcherName)
	} else {
		d.log("info", watcherName+" unavailable; polling the in-use state", "tick", d.Opt.Tick)
	}
	tick := time.NewTimer(d.tickEvery(ino.ok()))
	defer tick.Stop()
	for {
		if closed(stopping) {
			d.log("info", "daemon stopping (asked to)")
			return nil
		}
		d.checkBinary()
		d.maybeTrashPurge()
		d.maybePickers() // local repair of the browsers' profile lists: also while paused, offline or not enrolled
		if e := d.engine(ctx); e != nil {
			if cfg, err := d.St.LoadConfig(); err == nil {
				e.Cfg = cfg
			}
			d.refreshKeys(ctx, e)
			d.applyIntervals(e.Cfg)
			d.maybeSyncConfig(ctx, e)
			if d.paused() {
				goto wait
			}
			var paths []string
			for _, m := range e.Cfg.Mappings {
				paths = append(paths, m.Path)
			}
			ino.Watch(paths)
			d.busy.Store(true) // profile work: a stop request lets it finish
			for _, m := range e.Cfg.Mappings {
				if ctx.Err() != nil || closed(stopping) {
					break
				}
				d.handle(ctx, e, m)
			}
			d.maybeSwitcher(e)
			for _, name := range e.WritePendingLooks() {
				d.log("info", "profile picker icon and colours updated", "profile", name)
			}
			d.busy.Store(false)
			d.maybeReport(ctx, e)
			d.maybeReportBases(ctx, e)
			d.maybeHardware(ctx, e)
			d.maybeAwaiting(ctx, e)
			if !closed(stopping) {
				d.busy.Store(true) // an update swaps the programs
				d.maybeUpdate(ctx, e)
				d.busy.Store(false)
			}
		}
	wait:
		d.maybeHealth(ctx, d.eng)
		d.diagSend(ctx)
		before := d.wall() // the wall clock: the monotonic one stands still while the computer sleeps
		select {
		case <-stopping:
			continue
		case <-ctx.Done():
			if closed(stopping) {
				continue
			}
			d.log("info", "daemon stopping (signal)")
			return nil
		case <-tick.C:
		case <-wake:
		}
		if asleep := time.Duration(d.wall() - before); asleep >= resumeGap {
			// foxsync doctor gives a computer that just woke up time for its first round
			d.log("info", resumedMsg, "after", asleep.Round(time.Minute))
		}
		if !tick.Stop() {
			select {
			case <-tick.C:
			default:
			}
		}
		tick.Reset(d.tickEvery(ino.ok()))
	}
}

func (d *Daemon) wall() int64 {
	if d.wallNow != nil {
		return d.wallNow()
	}
	return time.Now().UnixNano()
}

// A wait that took this long, far longer than any tick, means the computer was asleep or the program was suspended.
const (
	resumeGap  = 10 * time.Minute
	resumedMsg = "resumed after a pause"
)

// IdleTick is the loop period when inotify reports lock and compatibility.ini changes (PF-11): the
// timer then only drives the polling intervals, so waking every 5 s buys nothing.
const IdleTick = 30 * time.Second

// tickEvery is the loop period. An explicit Tick (--tick), the 5 s polling fallback without inotify
// and test mode (FOXSYNC_TEST=1: the e2e knobs shorten the intervals) keep Options.Tick; otherwise
// IdleTick, never longer than the push/poll intervals.
func (d *Daemon) tickEvery(inotifyOK bool) time.Duration {
	if !d.Opt.tickDefault || !inotifyOK || testknob.On() {
		return d.Opt.Tick
	}
	t := IdleTick
	for _, iv := range []time.Duration{d.pushEvery, d.pollEvery, d.Opt.RequestEvery} {
		if iv > 0 && iv < t {
			t = iv
		}
	}
	return t
}

// checkBinary restarts the daemon when its executable was replaced on disk (see Options.BinaryReplaced). It runs at
// the top of the loop, so no profile is in the middle of a merge or push; the single-instance lock and the log file
// are close-on-exec and go with the re-exec, and systemd gets a restart request instead. If the process is still
// alive afterwards (the restart is asynchronous or failed) it asks again no sooner than 30 s later.
func (d *Daemon) checkBinary() {
	if d.Opt.BinaryReplaced == nil || d.Opt.Restart == nil || time.Since(d.restartAt) < 30*time.Second {
		return
	}
	if !d.Opt.BinaryReplaced() {
		return
	}
	d.restartAt = time.Now()
	d.log("info", "the foxsync program file was replaced (manual update or reinstall); restarting to run the new version", "running", d.Opt.Version)
	d.diagWait.Wait()
	d.Opt.Restart(func(msg string, kv ...any) { d.log("info", msg, kv...) })
}

// maybeTrashPurge applies the owner's trash retention (`foxsync settings --trash-days`, default off): once a day it
// removes trash entries older than that. It never runs when the setting is off, logs every removal and works only
// inside <data>/trash (see engine.PurgeTrash).
func (d *Daemon) maybeTrashPurge() {
	if time.Since(d.trashAt) < 10*time.Minute {
		return
	}
	d.trashAt = time.Now()
	days := d.St.TrashDays()
	if days == 0 {
		return
	}
	stamp := d.St.TrashPurgeStamp()
	if b, err := os.ReadFile(stamp); err == nil {
		var ts int64
		if _, err := fmt.Sscan(strings.TrimSpace(string(b)), &ts); err == nil && time.Since(time.Unix(ts, 0)) < 24*time.Hour {
			return
		}
	}
	_ = os.WriteFile(stamp, []byte(fmt.Sprint(time.Now().Unix())+"\n"), 0o600)
	keep := time.Duration(days) * 24 * time.Hour
	removed, err := engine.PurgeTrash(d.St.TrashDir(), keep, time.Now())
	for _, name := range removed {
		d.log("info", "trash: removed an entry past the retention", "entry", name, "keep_days", days)
	}
	if err != nil {
		d.log("warn", "trash: could not remove everything", "err", err)
	}
}

// maybePickers keeps every browser folder's profile picker pointer and install default valid (DESIGN section 41). It
// only reads two small files per folder when nothing is wrong, so it runs every minute: a browser folder that was
// wiped or had profiles deleted by hand is repaired as soon as its browser is closed, not up to 10 minutes later.
func (d *Daemon) maybePickers() {
	if time.Since(d.pickersAt) < time.Minute {
		return
	}
	d.pickersAt = time.Now()
	var extra []discover.Root
	if cfg, err := d.St.LoadConfig(); err == nil {
		extra = cfg.ExtraRoots
	}
	pfix, perrs := engine.EnsurePickersIn(d.St.Env.Home, extra)
	for _, f := range pfix {
		d.log("info", "profile picker repaired", "family", f.Family, "file", f.File, "change", f.What, "backup", f.Backup)
	}
	for _, err := range perrs {
		d.log("warn", "could not check the browser's profile picker", "err", err)
	}
}

// maybeSwitcher lists synced profiles in the browser's profile switcher when only profiles.ini knows them (profiles
// created by foxsync before 0.8.0, or linked from such a profile). At most every 10 minutes; a running browser is
// skipped and retried later.
func (d *Daemon) maybeSwitcher(e *engine.Engine) {
	if time.Since(d.switcherAt) < 10*time.Minute {
		return
	}
	d.switcherAt = time.Now()
	fixed, flagged, errs := e.EnsureSwitcher()
	for _, f := range fixed {
		if f.Registered {
			d.log("info", "profile listed in the browser's profile list again", "profile", f.Name, "family", f.Family, "ini_backup", f.IniBackup)
			continue
		}
		bak := ""
		if f.Res != nil {
			bak = f.Res.StoreBackup
		}
		d.log("info", "profile added to the browser's profile switcher", "profile", f.Name, "family", f.Family, "store_backup", bak)
	}
	for _, f := range flagged { // one notification per profile and daemon run; the GUI shows it until fixed
		if d.unregNotified[f.Path] {
			continue
		}
		if d.unregNotified == nil {
			d.unregNotified = map[string]bool{}
		}
		d.unregNotified[f.Path] = true
		d.log("warn", "a synced profile is no longer in the browser's profile list", "profile", f.Name, "family", f.Family)
		d.notify("foxsync: a synced profile is missing from the browser", fmt.Sprintf("%q is synced with %q but %s no longer lists it. Open foxsync to list it again (Re-register) or stop syncing it (Stop syncing).", f.Name, f.Logical, f.Family))
	}
	for _, err := range errs {
		d.log("warn", "could not add a synced profile to the profile switcher", "err", err)
	}
}

// maybeAwaiting asks the server, at most once a minute, which approved computers of the account
// cannot read the profiles yet and lack a key THIS computer holds, and records the answer for the tray
// (state.WaitingDevices): "A new computer is waiting for your key". One cheap GET; nothing when this computer has
// no keys to share.
func (d *Daemon) maybeAwaiting(ctx context.Context, e *engine.Engine) {
	if ctx.Err() != nil || time.Since(d.awaitAt) < testknob.Millis("FOXSYNC_TEST_AWAIT_MS", time.Minute) {
		return
	}
	d.awaitAt = time.Now()
	ks := e.KeyStatus()
	if ks == nil || len(ks.Held) == 0 {
		_ = d.St.SaveWaitingDevices(nil, time.Now())
		return
	}
	held := map[string]bool{}
	for _, k := range ks.Held {
		held[k] = true
	}
	actx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	devs, err := e.API.AwaitingKey(actx)
	if err != nil {
		return // keep the last note; it expires by itself
	}
	var out []state.WaitingDevice
	var ids []string
	for _, dv := range devs {
		for _, k := range dv.Missing {
			if held[k] {
				out = append(out, state.WaitingDevice{ID: dv.ID, Name: dv.Name})
				ids = append(ids, dv.ID)
				break
			}
		}
	}
	_ = d.St.SaveWaitingDevices(out, time.Now())
	if key := strings.Join(ids, ","); key != d.awaitLogged {
		d.awaitLogged = key
		if len(out) > 0 {
			d.log("info", "computers waiting for a key this computer can share", "count", len(out))
		}
	}
}

// engine returns the engine, or nil when the device is not enrolled / has no master key yet. That
// is not an error: the daemon starts with the service, possibly before enroll finished, and then
// just waits quietly.
func (d *Daemon) engine(ctx context.Context) *engine.Engine {
	if d.localHold() {
		return nil
	}
	if d.eng != nil { // connected again (revoked, then approved): the old identity is no use any more
		if cfg, err := d.St.LoadConfig(); err == nil && cfg.DeviceID != "" && cfg.DeviceID != d.engDevice {
			d.log("info", "this computer was connected again", "device", cfg.DeviceID)
			d.eng = nil
		}
	}
	if d.eng != nil && time.Since(d.engineAt) < time.Hour {
		if d.eng.AdoptNewerPolicy() {
			d.log("info", "newer sync rules taken over", "version", d.eng.Pol.Version)
		}
		return d.eng
	}
	open := d.Opt.OpenEngine
	if open == nil {
		open = func(ctx context.Context) (*engine.Engine, error) {
			return engine.Open(ctx, d.St, io.Discard, io.Discard)
		}
	}
	// Not enrolled: look at the config before any network use, retry slowly.
	if d.eng == nil {
		cfg, err := d.St.LoadConfig()
		if err != nil || cfg.Server == "" || cfg.DeviceID == "" {
			if !d.notReady {
				d.notReady = true
				d.log("info", "not connected yet; waiting (run: foxsync enroll --server <origin>)")
			}
			select {
			case <-ctx.Done():
			case <-time.After(retryWait()):
			}
			return nil
		}
	}
	e, err := open(ctx)
	if err != nil {
		if api.IsAccountDisabled(err) {
			d.setDisabled(err)
			return nil
		}
		d.noteLogin(err)
		d.noteServer(err)
		if !api.IsRejected(err) { // a refused login is recorded as that, once
			d.diagFailed(diag.StepStart, err)
		}
		if d.eng != nil {
			return d.eng // keep the old engine, policy refresh failed
		}
		d.log("warn", "cannot open engine", "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(retryWait()):
		}
		return nil
	}
	d.notReady = false
	d.eng, d.engineAt, d.engDevice = e, time.Now(), e.Cfg.DeviceID
	d.log("info", "engine ready", "device", e.Cfg.DeviceID)
	return e
}

// maybeReport sends the variant report (metadata for the GUI) after something changed (at most every
// 30 s) and at least every 5 minutes. Failure is only logged.
func (d *Daemon) maybeReport(ctx context.Context, e *engine.Engine) {
	since := time.Since(d.reportedAt)
	if !(d.dirty && since >= 30*time.Second) && since < 5*time.Minute {
		return
	}
	d.reportedAt = time.Now()
	d.dirty = false
	if err := e.ReportVariants(ctx); err != nil {
		if api.IsAccountDisabled(err) {
			d.setDisabled(err)
			return
		}
		d.log("warn", "variant report failed", "err", err)
	}
}

// maybeHardware keeps the server's picture of this computer's hardware current (design section 99). The engine reads
// and sends at most once a day; after a failure it is tried again in an hour.
func (d *Daemon) maybeHardware(ctx context.Context, e *engine.Engine) {
	if time.Since(d.hardwareFailed) < time.Hour {
		return
	}
	if err := e.ReportHardware(ctx, d.Opt.Version+" "+exeStamp()); err != nil {
		d.hardwareFailed = time.Now()
		if api.IsAccountDisabled(err) {
			d.setDisabled(err)
			return
		}
		d.log("warn", "hardware report failed", "err", err)
	}
}

// maybeReportBases tells the server which snapshots this computer holds as bases (once per round, only when they
// changed or every hour). An older server without the route is skipped quietly.
func (d *Daemon) maybeReportBases(ctx context.Context, e *engine.Engine) {
	if err := d.bases.maybe(ctx, time.Now(), e.CollectBases, e.ReportBases); err != nil {
		if api.IsAccountDisabled(err) {
			d.setDisabled(err)
			return
		}
		d.log("warn", "base report failed", "err", err)
	}
}

// retryWait is the first retry delay after a failure and the pause while the device is not enrolled
// (30 s; the e2e scripts shorten it through FOXSYNC_TEST_RETRY_MS, see internal/testknob).
func retryWait() time.Duration { return testknob.Millis("FOXSYNC_TEST_RETRY_MS", 30*time.Second) }

// accountRecheck is how often a disabled account is looked at again.
const accountRecheck = 15 * time.Minute

// paused: the account is disabled, or the owner paused syncing (tray / foxsync pause).
func (d *Daemon) paused() bool { return d.localHold() || d.St.AccountPaused() }

// localHold: the account is disabled or this computer was paused by its owner. Both stop all network use;
// the account-wide pause from the web app (AccountPaused) still lets the daemon poll to learn about a resume.
func (d *Daemon) localHold() bool { return time.Now().Before(d.disabledUntil) || d.St.UserPaused() }

// setDisabled handles 403 account_disabled: one clear log line, then no work and no requests except a
// recheck every accountRecheck, so a disabled account does not hammer the server or fill the log.
func (d *Daemon) setDisabled(err error) {
	d.disabledUntil = time.Now().Add(accountRecheck)
	d.keysAt = time.Time{}
	if !d.disabledLogged {
		d.disabledLogged = true
		d.log("error", "the account of this computer is disabled by an administrator; syncing is paused and rechecked every 15 minutes", "err", err)
	}
}

// noteLogin tells the tray whether the server still accepts this computer. Other errors say nothing about that.
func (d *Daemon) noteLogin(err error) {
	if api.IsRejected(err) {
		d.diagFailed(diag.StepLogin, err)
	}
	if err == nil || api.IsRejected(err) {
		_ = d.St.SetRejected(err != nil)
	}
}

func (d *Daemon) clearDisabled() {
	if d.disabledLogged {
		d.disabledLogged = false
		d.log("info", "the account is enabled again; syncing resumed")
	}
}

// refreshKeys pulls newly shared keys from the server (at most once a minute) so they work without a
// restart. A failure is logged when it changes, never fatal.
func (d *Daemon) refreshKeys(ctx context.Context, e *engine.Engine) {
	if time.Since(d.keysAt) < testknob.Millis("FOXSYNC_TEST_KEYS_MS", time.Minute) {
		return
	}
	d.keysAt = time.Now()
	r, err := e.RefreshKeys(ctx)
	if err != nil {
		if api.IsAccountDisabled(err) {
			d.setDisabled(err)
			return
		}
		d.noteLogin(err)
		d.noteServer(err)
		if s := err.Error(); s != d.lastKeyErr {
			d.lastKeyErr = s
			d.log("warn", "key refresh failed", "err", err)
		}
		return
	}
	d.lastKeyErr = ""
	d.noteLogin(nil)
	d.noteServer(nil)
	d.clearDisabled()
	links := len(e.Cfg.Mappings)
	n := e.ReconcileDeleted(ctx)
	if len(e.Cfg.Mappings) > links-n { // a restored profile was linked again
		d.dirty = true
		d.log("info", "a restored synced profile was synced again on this computer")
	}
	if n > 0 {
		d.dirty = true
		d.log("info", "a synced profile was deleted on the server: its local profiles stopped syncing and were kept; review them in the foxsync GUI", "unlinked", n)
		d.notify("foxsync: a synced profile was deleted", "It was deleted from the server. The browser profile on this computer stopped syncing and was kept. Open foxsync to review it.")
	}
	for _, id := range e.RetryPendingShares(ctx) { // key shares that waited for the other computer's key copy
		d.log("info", "shared the encryption keys with a computer that was waiting for its key copy", "device", id)
	}
	if len(r.Added) > 0 {
		d.log("info", "received encryption keys from another computer", "keys", strings.Join(r.Added, ","))
	}
	var pend []string
	for _, k := range r.Unconfirmed {
		pend = append(pend, k.KeyID)
	}
	if key := strings.Join(pend, ","); key != d.keyOfferLogged {
		d.keyOfferLogged = key
		if key != "" {
			d.log("warn", "the server offered this computer an encryption key it does not trust; it is not used until you confirm its check code (foxsync key confirm, or the foxsync GUI)", "keys", key)
			d.notify("foxsync: an unconfirmed key was offered", "The server offered this computer an encryption key that no key it trusts vouches for. It is not used. Open foxsync to compare its check code, or ignore it if you did not share a key.")
		}
	}
	if r.PrimaryNote != d.primaryLogged {
		d.primaryLogged = r.PrimaryNote
		if r.PrimaryNote != "" {
			d.log("warn", r.PrimaryNote)
		}
	}
}

// quotaWait is how long all work pauses after a quota refusal: until the per-day commit limit resets (at most a
// day), else a quarter of an hour (storage frees up when the owner deletes profiles or an administrator raises it).
func quotaWait(ae *api.APIError) time.Duration {
	if d := testknob.Millis("FOXSYNC_TEST_QUOTA_MS", 0); d > 0 {
		return d
	}
	if ae.Quota == "commits_per_day" && ae.RetryAfter > 0 {
		return time.Duration(min(max(ae.RetryAfter, 60), 86400)+5) * time.Second
	}
	return 15 * time.Minute
}

// setQuota handles 429 quota_exceeded: one clear log line per change, a note for the tray and the local GUI, and no
// more attempts until quotaWait has passed (the server is not hammered).
func (d *Daemon) setQuota(m state.Mapping, ae *api.APIError) {
	wait := quotaWait(ae)
	d.quotaUntil = time.Now().Add(wait)
	msg := ae.QuotaMessage()
	note := &state.QuotaNote{Quota: ae.Quota, Limit: ae.Limit, Used: ae.Used, Message: msg, At: time.Now().UnixMilli(), RetryAt: d.quotaUntil.UnixMilli()}
	if old, err := d.St.RawQuotaNote(); err == nil && old != nil {
		note.Copies = old.Copies
	}
	if !slices.Contains(note.Copies, m.Key()) {
		note.Copies = append(note.Copies, m.Key())
	}
	_ = d.St.SaveQuotaNote(note)
	if msg != d.quotaMsg {
		d.quotaMsg = msg
		d.log("warn", "sync failed: "+msg, "retry_in", wait.Round(time.Second))
		d.notify("foxsync: syncing paused", msg)
	}
	d.dirty = true
}

// tooOldWait is how long uploads rest after a 426 agent_too_old (the e2e scripts shorten it).
func tooOldWait() time.Duration { return testknob.Millis("FOXSYNC_TEST_TOOOLD_MS", 10*time.Minute) }

// setTooOld handles 426 agent_too_old (DESIGN section 58): the server refuses uploads from this version. One log line,
// a note for the tray, the GUI and the CLI, an update check at the next look (maybeUpdate), and no upload attempts
// for tooOldWait, so the server is not hammered and the log does not fill up. Reads and pulls carry on.
func (d *Daemon) setTooOld(err error) {
	d.tooOldUntil = time.Now().Add(tooOldWait())
	d.updateNow = true
	msg := api.AgentTooOldMessage
	if !d.tooOldLogged {
		d.tooOldLogged = true
		line := "uploads refused: this version is too old; checking for an update"
		var ae *api.APIError
		if errors.As(err, &ae) && ae.MinVersion != "" {
			line = "uploads refused: this version is too old; the server needs " + ae.MinVersion + " or newer; checking for an update"
		}
		d.log("warn", line, "installed", d.Opt.Version)
		d.notify("foxsync: update needed", msg)
	}
	_ = d.St.SaveQuotaNote(&state.QuotaNote{Quota: "agent_too_old", AgentVersion: d.Opt.Version, Message: msg, At: time.Now().UnixMilli(), RetryAt: d.tooOldUntil.UnixMilli()})
	d.dirty = true
}

// clearQuota runs after a push or sync of a copy that went through. It ends the holds, and takes that copy out of the
// note for the tray and the GUI unless something of it is still waiting. A usage limit refused particular copies, so
// another copy getting through proves nothing about them. quotaMsg is kept so the same refusal coming back is not
// announced again. The too-old state is only cleared when something was really committed: a push with nothing to
// upload proves nothing about the server's floor. A new version starts a new process, without the state.
func (d *Daemon) clearQuota(m state.Mapping, res []engine.LayerResult) {
	committed := committedAny(res)
	d.quotaUntil = time.Time{}
	if committed && !d.tooOldUntil.IsZero() {
		d.tooOldUntil, d.tooOldLogged = time.Time{}, false
	}
	n, err := d.St.RawQuotaNote()
	if err != nil || n == nil {
		return
	}
	if n.Quota == "agent_too_old" || len(n.Copies) == 0 { // a note of an older version names no copy
		if committed && d.tooOldUntil.IsZero() {
			_ = d.St.SaveQuotaNote(nil)
		}
		return
	}
	if len(engine.DeferredOf(res)) > 0 {
		// something of this copy is still waiting, perhaps the very file that was refused
		if committed && !n.Passed {
			n.Passed, n.Message = true, "A usage limit was reached earlier; what it refused may still be waiting."
			_ = d.St.SaveQuotaNote(n)
		}
		return
	}
	left := slices.DeleteFunc(slices.Clone(n.Copies), func(k string) bool {
		return k == m.Key() || d.eng != nil && d.eng.Cfg != nil && !slices.ContainsFunc(d.eng.Cfg.Mappings, func(x state.Mapping) bool { return x.Key() == k })
	})
	switch {
	case len(left) == len(n.Copies):
	case len(left) == 0:
		_ = d.St.SaveQuotaNote(nil)
	default:
		n.Copies = left
		_ = d.St.SaveQuotaNote(n)
	}
}

func committedAny(res []engine.LayerResult) bool {
	for _, r := range res {
		if r.Status == engine.StPushed || r.Status == engine.StMerged {
			return true
		}
	}
	return false
}

func (d *Daemon) fail(w *watch, m state.Mapping, what string, err error) {
	if errors.Is(err, context.Canceled) {
		return // the program is being stopped; nothing failed
	}
	if api.IsAccountDisabled(err) {
		d.setDisabled(err)
		return
	}
	if api.IsAgentTooOld(err) {
		d.setTooOld(err)
		w.nextTry = d.tooOldUntil
		return
	}
	if ae, ok := api.AsQuota(err); ok {
		d.setQuota(m, ae)
		w.nextTry = d.quotaUntil
		return
	}
	if base := retryWait(); w.backoff < base {
		w.backoff = base
	} else {
		w.backoff = min(w.backoff*2, 30*time.Minute)
	}
	w.nextTry = time.Now().Add(w.backoff)
	d.noteRoundHealth(m, err)
	d.log("warn", what+" failed", "profile", m.LogicalID, "family", m.Family, "err", err, "retry_in", w.backoff)
}

func (d *Daemon) ok(w *watch, m state.Mapping) {
	w.backoff, w.nextTry = 0, time.Time{}
	d.noteRoundHealth(m, nil)
}

// handle runs one round for one linked profile.
func (d *Daemon) handle(ctx context.Context, e *engine.Engine, m state.Mapping) {
	fi, err := os.Stat(m.Path)
	if err != nil || !fi.IsDir() {
		return
	}
	in, _ := discover.InUse(m.Path)
	w := d.ws[m.Path]
	if w == nil {
		w = &watch{open: in}
		d.ws[m.Path] = w
	}
	defer func() {
		if w.known && w.open != in {
			d.dirty = true // browser started or exited
		}
		w.known, w.open = true, in
	}()

	// A profile whose key this device does not hold is skipped (one log line), never retried in a loop;
	// it starts syncing by itself once the key is shared.
	if err := e.CheckKey(ctx, m.LogicalID); err != nil {
		if nk, ok := engine.IsNeedKey(err); ok {
			if !w.warnedNoKey {
				w.warnedNoKey = true
				d.log("warn", "profile skipped: this computer does not have its encryption key; share the key from another computer or run `foxsync unlock --recovery-key <key>`", "profile", m.LogicalID, "key", nk.KeyID)
			}
			return
		}
		if de, ok := engine.IsDeleted(err); ok {
			// the engine already took the link off and recorded a notice (DESIGN section 24); the local profile is untouched
			if !w.warnedDeleted {
				w.warnedDeleted = true
				d.log("info", "its synced profile was deleted on the server: no longer synced, the local profile is kept; review it in the foxsync GUI", "profile", de.ID, "path", m.Path)
				d.notify("foxsync: a synced profile was deleted", "\""+m.LogicalName+"\" was deleted from the server. The browser profile on this computer stopped syncing and was kept. Open foxsync to review it.")
				d.dirty = true
			}
			return
		}
		if !time.Now().Before(w.nextTry) {
			d.diagFailed(diag.StepKey, err)
			d.fail(w, m, "key lookup", err)
		}
		return
	}
	if w.warnedNoKey {
		w.warnedNoKey = false
		d.log("info", "encryption key available; profile syncing again", "profile", m.LogicalID)
	}
	if d.guard(ctx, e, m, in, w) {
		return // contaminated by the other browser: nothing is synced until repaired
	}
	if time.Now().Before(w.nextTry) || time.Now().Before(d.quotaUntil) {
		return
	}
	// A profile linked to a synced profile that already has data: its first transfer (adopt or merge, as chosen
	// when it was linked) runs by itself as soon as the browser is closed.
	if d.firstTransfer(ctx, e, m, in, w) {
		return
	}
	// Bookmarks that could not be written into a new profile are added once the browser has made places.sqlite
	// and is closed; until then pushes leave bookmarks alone (engine.pushLayer).
	if m.BookmarksPending && !in {
		if d.resolveBookmarks(ctx, e, m, w) {
			return // it synced the profile as part of it
		}
	}
	// changes of others, or the first transfer, wait for this browser to close
	d.noteHeld(m, in && (w.notified != "" || m.FirstTransfer != ""))
	now := time.Now()
	switch {
	case w.known && w.open && !in:
		d.log("info", "browser exited; final sync", "profile", m.LogicalID, "family", m.Family)
		d.sync(ctx, e, m, w)
		w.lastPoll, w.lastClosed = time.Now(), time.Now()
		w.notified = ""
	case in:
		if !w.known || !w.open {
			d.log("info", "browser running", "profile", m.LogicalID, "family", m.Family)
		}
		if w.lastPush.IsZero() || now.Sub(w.lastPush) >= d.pushEvery {
			d.push(ctx, e, m, w)
		}
		if now.Sub(w.lastPoll) >= d.pollEvery {
			w.lastPoll = now
			d.checkWaiting(ctx, e, m, w)
		}
	default:
		if w.lastPoll.IsZero() || now.Sub(w.lastPoll) >= d.pollEvery {
			w.lastPoll = now
			moved, err := d.headsMoved(ctx, e, m)
			if err != nil {
				d.diagFailed(diag.StepSync, err)
				d.fail(w, m, "poll", err)
				return
			}
			if moved || w.lastClosed.IsZero() || now.Sub(w.lastClosed) >= d.Opt.ClosedCheckEvery {
				w.lastClosed = now
				d.sync(ctx, e, m, w)
			}
		}
	}
}

// headAge is how old the cached heads of the last profile list may be for a poll: never older than
// half the poll interval, so a short interval (tests) keeps asking the server.
func (d *Daemon) headAge() time.Duration { return min(engine.HeadMaxAge, d.pollEvery/2) }

func (d *Daemon) headsMoved(ctx context.Context, e *engine.Engine, m state.Mapping) (bool, error) {
	moved := false
	for _, l := range policy.LayerNames(m.Family) {
		head, err := e.HeadCached(ctx, m.LogicalID, l, d.headAge())
		if err != nil {
			return false, err
		}
		base, _ := e.St.Base(m.Key(), l)
		if e.Waits(ctx, m, l, base, head) {
			moved = true
		}
	}
	return moved, nil
}

// needsAdoption says whether the profile still waits for its first transfer (no quiet logging): used by the
// requested sync, which leaves such profiles to the normal rounds.
func (d *Daemon) needsAdoption(ctx context.Context, e *engine.Engine, m state.Mapping) bool {
	need, err := e.NeedsFirstTransfer(ctx, m, d.headAge())
	return err == nil && need && !e.OnlyOwnPartMissing(m)
}

// firstTransfer runs the pending first transfer of a linked profile. It returns true while the profile must not be
// synced normally (waiting for the browser, or the transfer ran / failed this round).
func (d *Daemon) firstTransfer(ctx context.Context, e *engine.Engine, m state.Mapping, in bool, w *watch) bool {
	need, err := e.NeedsFirstTransfer(ctx, m, d.headAge())
	if err != nil {
		return false // transient: the normal path reports it
	}
	if !need {
		if m.FirstTransfer != "" {
			e.SetFirstTransfer(m, "") // the synced profile has no data (any more): nothing to transfer
			d.dirty = true
		}
		w.warnedUnsynced = false
		return false
	}
	// A Chromium profile whose shared part is synced and only waits for the browser's own part (History, which an open
	// browser holds) syncs on as usual: nothing of it can be overwritten, and the rest must not stand still.
	if in && e.OnlyOwnPartMissing(m) {
		return false
	}
	intent := m.FirstTransfer
	if intent == "" {
		// a link made before the first transfer was recorded: keep both sides, the safest default
		intent = state.TransferMerge
		e.SetFirstTransfer(m, intent)
		d.dirty = true
		d.log("warn", "profile was linked without a recorded choice for the first transfer; treating it as merge (keeps both sides)", "profile", m.LogicalID)
	}
	if in {
		d.noteHeld(m, true)
		if !w.warnedUnsynced {
			w.warnedUnsynced = true
			d.log("warn", "profile was never synced and waits for the browser to close to join the synced profile", "profile", m.LogicalID, "intent", intent)
			d.notifyAt("foxsync: waiting for "+browserName(m.Family),
				fmt.Sprintf("Close %s to let profile %q join the synced profile \"%s\". foxsync does it by itself and keeps a backup.", browserName(m.Family), filepath.Base(m.Path), m.LogicalName), "/profile/"+m.LogicalID)
		}
		return true
	}
	d.log("info", "first transfer", "profile", m.LogicalID, "intent", intent)
	tr, err := e.FirstTransfer(ctx, m, intent)
	d.dirty = true
	if err != nil {
		var inuse *engine.ErrInUse
		if errors.As(err, &inuse) {
			return true // the browser started again; try when it closes
		}
		d.fail(w, m, "first transfer", err)
		return true
	}
	d.ok(w, m)
	w.warnedUnsynced = false
	d.log("info", "first transfer finished; a backup was taken first", "profile", m.LogicalID, "intent", tr.Intent, "backup", filepath.Base(tr.Backup))
	if len(tr.SignIn) > 0 {
		d.log("warn", "add-ons that start without data on this computer: "+strings.Join(tr.SignIn, "; "), "profile", m.LogicalID)
		d.notifyAt("foxsync: sign in to add-ons", strings.Join(tr.SignIn, "\n"), "/profile/"+m.LogicalID)
	}
	return true
}

func browserName(family string) string { return discover.BrowserTitle(family) }

// resolveBookmarks adds the synced bookmarks to a profile that had no places.sqlite when it was filled. It returns
// true when it did the work (or failed doing it), false when there is nothing to do yet (no places.sqlite).
func (d *Daemon) resolveBookmarks(ctx context.Context, e *engine.Engine, m state.Mapping, w *watch) bool {
	if _, err := os.Stat(filepath.Join(m.Path, "places.sqlite")); err != nil {
		return false
	}
	done, err := e.ResolveBookmarksPending(ctx, m)
	d.dirty = true
	if err != nil {
		var inuse *engine.ErrInUse
		if !errors.As(err, &inuse) {
			d.fail(w, m, "bookmark apply", err)
		}
		return true
	}
	if done {
		d.ok(w, m)
		d.log("info", "synced bookmarks added to the profile; a backup was taken first", "profile", m.LogicalID)
	}
	return true
}

func (d *Daemon) push(ctx context.Context, e *engine.Engine, m state.Mapping, w *watch) {
	res, err := e.PushProfile(engine.Background(ctx), m)
	w.lastPush = time.Now()
	d.dirty = true
	var ce *engine.ConflictError
	switch {
	case errors.As(err, &ce):
		d.fail(w, m, "push (conflict)", err)
	case err != nil:
		d.fail(w, m, "push", err)
	default:
		d.ok(w, m)
		d.clearQuota(m, res)
		if engine.Waiting(res) {
			e.NoteRound(m) // the round went through, but the computer is not in sync
		} else {
			e.NotePushed(m)
		}
		d.logResults("pushed while running", m, res)
		d.checkWaiting(ctx, e, m, w)
	}
}

func (d *Daemon) sync(ctx context.Context, e *engine.Engine, m state.Mapping, w *watch) {
	o := e.SyncProfile(ctx, m)
	w.lastPush = time.Now()
	d.dirty = true
	switch {
	case o.Err != nil:
		var inuse *engine.ErrInUse
		if errors.As(o.Err, &inuse) {
			d.log("info", "browser started again; apply postponed", "profile", m.LogicalID)
			return
		}
		d.fail(w, m, "sync", o.Err)
	case o.Conflict != nil:
		d.fail(w, m, "sync (conflict)", o.Conflict)
	default:
		d.ok(w, m)
		d.clearQuota(m, o.Pushed)
		d.logResults("synced", m, o.Pushed)
		if o.Applied != nil {
			d.log("info", "applied remote changes", "profile", m.LogicalID, "layers", len(o.Applied.Applied))
			if a := o.Applied.Apply; a != nil && len(a.Kept) > 0 {
				d.log("warn", "files kept as they are, the synced version was not written over them", "profile", m.LogicalID, "files", strings.Join(a.Kept, "; "))
			}
		}
	}
}

func (d *Daemon) logResults(msg string, m state.Mapping, res []engine.LayerResult) {
	if n := len(engine.DeferredOf(res)); n > 0 {
		d.log("info", "files held locked by the browser deferred until it closes", "profile", m.LogicalID, "files", n)
	}
	// once per problem: only warnings that are new or whose error changed, and one line when a file recovers
	fresh, recovered := engine.SkippedChanges(res)
	for _, w := range fresh {
		d.log("warn", w, "profile", m.LogicalID)
	}
	for _, f := range recovered {
		d.log("info", "file can be read again and is synced: "+f, "profile", m.LogicalID)
	}
	for _, r := range res {
		if r.Status == engine.StUnchanged {
			continue
		}
		kv := []any{"profile", m.LogicalID, "layer", r.Layer, "status", r.Status, "snapshot", r.Snapshot}
		switch r.Status {
		case engine.StPushed, engine.StMerged:
			d.log("info", msg, append(kv, "changed", engine.ChangeList(r.Changed, 200))...)
		case engine.StWaiting:
			d.log("info", "a change that keeps making itself waits", append(kv, "waits", engine.ChangeList(r.Changed, 200))...)
		default:
			d.log("info", msg, kv...)
		}
	}
}

// checkWaiting logs (once per remote state) that remote changes wait for the browser to close. There is no desktop
// notification: the changes are applied by themselves when the browser closes, and a push by the other variant of
// the same profile on this computer would only make it noise.
func (d *Daemon) checkWaiting(ctx context.Context, e *engine.Engine, m state.Mapping, w *watch) {
	var key []string
	for _, l := range policy.LayerNames(m.Family) {
		head, err := e.HeadCached(ctx, m.LogicalID, l, d.headAge())
		if err != nil {
			return
		}
		base, _ := e.St.Base(m.Key(), l)
		if e.Waits(ctx, m, l, base, head) {
			key = append(key, l+":"+head)
		}
	}
	if len(key) == 0 {
		w.notified = ""
		return
	}
	k := strings.Join(key, ",")
	if k == w.notified {
		return
	}
	w.notified = k
	d.log("info", "remote changes are waiting for the browser to close", "profile", m.LogicalID)
}

// guard implements the cross-browser guard (DESIGN 6.4). It returns true while the profile must
// not be synced.
func (d *Daemon) guard(ctx context.Context, e *engine.Engine, m state.Mapping, in bool, w *watch) bool {
	seen := extcompat.LastFamily(m.Path)
	g, _ := d.St.Guard()
	ent, flagged := g[m.Path]
	if seen == "" || seen == m.Family {
		if flagged {
			_ = d.St.SetGuard(m.Path, ent, false) // the right browser opened it again: resolved
			d.log("info", "cross-browser flag cleared", "profile", m.LogicalID)
		}
		w.warnedGuardHold = false
		return false
	}
	sum := compatSum(m.Path)
	if !flagged || ent.CompatSum != sum {
		ent = state.GuardEntry{Path: m.Path, Expected: m.Family, Seen: seen, Since: time.Now().Unix(), CompatSum: sum}
		_ = d.St.SetGuard(m.Path, ent, true)
		d.log("warn", "synced profile was last opened by the other browser", "profile", m.LogicalID, "linked_as", m.Family, "opened_by", seen)
		d.notifyAt("foxsync", fmt.Sprintf("Profile %q (%s) was opened with %s. Its %s-only files will be restored when that browser closes. To use it from %s safely, open the profile in foxsync and press \"Add to %s\".", m.LogicalName, m.Family, seen, m.Family, seen, browserName(seen)), "/profile/"+m.LogicalID)
	}
	if in {
		return true // wait for that browser to exit
	}
	if !ent.Restored {
		rr, err := e.RestoreProfile(ctx, m, engine.RestoreOpts{Layers: []string{m.Family}}) // backs up first
		if err != nil {
			if !w.warnedGuardHold {
				w.warnedGuardHold = true
				d.log("warn", "could not restore native files after cross-browser use", "profile", m.LogicalID, "err", err)
			}
			return true
		}
		ent.Restored, ent.RestoredAt, ent.Backup = true, time.Now().Unix(), filepath.Base(rr.Backup)
		_ = d.St.SetGuard(m.Path, ent, true)
		d.log("info", "native files restored from the family layer; a backup was taken first", "profile", m.LogicalID, "layer", m.Family)
	}
	return false
}

func compatSum(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "compatibility.ini"))
	if err != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// applyIntervals re-resolves the push / poll intervals (flag > web setting > config.json > default) so a change
// made in the web app takes effect without a restart.
func (d *Daemon) applyIntervals(cfg *state.Config) {
	push, poll := d.St.EffectiveIntervals(cfg, d.Opt.PushEvery, d.Opt.PollEvery)
	if (push.Every != d.pushEvery || poll.Every != d.pollEvery) && d.pushEvery > 0 && d.cfgAt != (time.Time{}) {
		d.log("info", "sync intervals changed", "push_every", push.Every, "push_source", push.Source, "poll_every", poll.Every, "poll_source", poll.Source)
	}
	d.pushEvery, d.pollEvery = push.Every, poll.Every
}

// maybeSyncConfig is the daemon's lightweight poll of the account's sync control (one small GET every
// RequestEvery): it caches the web-managed settings (offline daemons keep the last known values) and runs a
// sync of every linked profile when "Ask my computers to sync" was pressed after the last request this
// device handled.
func (d *Daemon) maybeSyncConfig(ctx context.Context, e *engine.Engine) {
	if time.Since(d.cfgAt) < d.Opt.RequestEvery || ctx.Err() != nil {
		return
	}
	first := d.cfgAt.IsZero()
	d.cfgAt = time.Now()
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	sc, err := e.API.SyncConfig(cctx)
	if err != nil {
		if api.IsAccountDisabled(err) {
			d.setDisabled(err)
			return
		}
		if s := err.Error(); s != d.cfgErr {
			d.cfgErr = s
			d.log("warn", "sync settings check failed; keeping the last known settings", "err", err)
		}
		return
	}
	d.cfgErr = ""
	old := d.seenSettings
	cur := state.SyncSettingsCache{PushEveryMin: sc.Settings.PushEveryMin, PollEveryMin: sc.Settings.PollEveryMin, Paused: sc.Settings.Paused, AutoUpdate: sc.Settings.AutoUpdate, FetchedAt: time.Now().UnixMilli()}
	changed := !eqInt(old.PushEveryMin, cur.PushEveryMin) || !eqInt(old.PollEveryMin, cur.PollEveryMin) || old.Paused != cur.Paused || !eqBool(old.AutoUpdate, cur.AutoUpdate)
	_ = d.St.SaveSyncSettings(cur)
	d.seenSettings = cur
	if changed && !first {
		d.log("info", "sync settings changed on the website", "push_every_min", intStr(cur.PushEveryMin), "poll_every_min", intStr(cur.PollEveryMin), "paused", cur.Paused, "auto_update", boolStr(cur.AutoUpdate))
	}
	d.applyIntervals(e.Cfg)
	if cur.Paused || d.St.UserPaused() || sc.SyncRequestedAt == nil {
		return
	}
	at := *sc.SyncRequestedAt
	if at <= d.St.Time("syncreq", "device") {
		return
	}
	_ = d.St.SetTime("syncreq", "device", at) // handled once per request, also when some profile fails
	d.log("info", "sync requested on the website or another computer; syncing every synced profile", "requested_at", at)
	e.RefreshPolicy(ctx)
	n := 0
	for _, m := range e.Cfg.Mappings {
		if ctx.Err() != nil {
			break
		}
		if err := e.CheckKey(ctx, m.LogicalID); err != nil {
			continue
		}
		w := d.ws[m.Path]
		if w == nil {
			in, _ := discover.InUse(m.Path)
			w = &watch{open: in}
			d.ws[m.Path] = w
		}
		if d.needsAdoption(ctx, e, m) {
			continue
		}
		d.sync(ctx, e, m, w)
		n++
	}
	d.log("info", "requested sync finished", "profiles", n)
	d.reportedAt = time.Now()
	if err := e.ReportVariants(ctx); err != nil {
		d.log("warn", "variant report failed", "err", err)
	}
}

func eqInt(a, b *int) bool    { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }
func eqBool(a, b *bool) bool  { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }
func eqStr(a, b *string) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }
func strStr(a *string) string {
	if a == nil {
		return "default"
	}
	return *a
}
func boolStr(a *bool) string {
	if a == nil {
		return "default"
	}
	return fmt.Sprint(*a)
}
func intStr(a *int) string {
	if a == nil {
		return "default"
	}
	return fmt.Sprint(*a)
}

// targetKeyOf is what the daemon compares to notice a new announcement: the version, a roll back, and a lock (a lock or its
// removal at the same version changes nothing to install, but status and the GUI must say it, so it is looked at again).
func targetKeyOf(t api.Target) string {
	key := t.Version
	if t.Rollback {
		key += "!"
	}
	if t.Locked {
		key += "L"
	}
	return key
}

func (d *Daemon) updateStamp() string { return filepath.Join(d.St.Env.DataDir, "update-check") }

// maybeUpdate is the daily update check (see Options.AutoUpdate). The effective "install updates automatically"
// (server policy > this device > account > default on) decides what a check does: install, or only record that a
// newer release exists. Turning it on while an update is waiting installs it at the next look instead of tomorrow.
func (d *Daemon) maybeUpdate(ctx context.Context, e *engine.Engine) {
	if d.Opt.AutoUpdate == nil || ctx.Err() != nil {
		return
	}
	eff := d.St.EffectiveAutoUpdate(e.Pol.AutoUpdateEnabled())
	turnedOn := d.autoSeen && !d.autoPrev && eff.On
	if !d.autoSeen || d.autoPrev != eff.On {
		d.log("info", "automatic updates", "install_automatically", eff.On, "source", eff.Source)
	}
	d.autoSeen, d.autoPrev = true, eff.On
	due := true
	if b, err := os.ReadFile(d.updateStamp()); err == nil {
		var ts int64
		if _, err := fmt.Sscan(strings.TrimSpace(string(b)), &ts); err == nil && time.Since(time.Unix(ts, 0)) < d.Opt.UpdateEvery {
			due = false
		}
	}
	if d.updateNow {
		d.updateNow, due = false, true
	}
	if !d.updateRetry.IsZero() && !time.Now().Before(d.updateRetry) {
		due = true
	}
	if !due && turnedOn && d.St.LoadPendingUpdate(d.Opt.Version) != nil {
		due = true
	}
	// the server names the version the computers run (DESIGN section 49): when that changes, look now, not tomorrow
	if t := api.SeenTarget(); t != nil {
		if key := targetKeyOf(*t); key != d.targetKey {
			d.targetKey = key
			due = true
		}
	}
	if !due {
		return
	}
	if eff.PolicyOff && !d.updateOffLogged {
		d.updateOffLogged = true
		d.log("info", "self-update is switched off by the server policy (auto_update=false); only checking for a newer release")
	} else if !eff.PolicyOff {
		d.updateOffLogged = false
	}
	_ = os.WriteFile(d.updateStamp(), []byte(fmt.Sprint(time.Now().Unix())+"\n"), 0o600) // before the call: a failing check is not retried every tick
	d.updateRetry = time.Time{}                                                          // set again below when this one fails on the way to the server
	uctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if !eff.On {
		d.checkOnly(uctx, eff)
		return
	}
	updated, detail, err := d.Opt.AutoUpdate(uctx)
	if err == nil {
		d.updateFails = 0
	}
	switch {
	case err != nil && errors.Is(err, release.ErrPlaceholderKey):
		d.log("info", "self-update is disabled: the release signing key is not configured in this build")
		d.Opt.AutoUpdate = nil // nothing can change until a new binary is installed
	case err != nil:
		d.diagFailed(diag.StepUpdateInstall, err)
		if wait, ok := updateRetryWait(err, d.updateFails); ok {
			d.updateFails++
			d.updateRetry = time.Now().Add(wait)
			d.log("warn", "update check failed", "err", err, "again_in", wait.String())
		} else {
			d.log("warn", "update check failed", "err", err)
		}
	case updated:
		_ = d.St.SetPendingUpdate(nil)
		d.log("info", "agent updated; restarting", "detail", detail, "from", d.Opt.Version)
		if d.Opt.Restart != nil {
			d.diagWait.Wait()
			d.Opt.Restart(func(msg string, kv ...any) { d.log("info", msg, kv...) })
		}
	default:
		_ = d.St.SetPendingUpdate(nil)
		d.log("info", "update check", "result", detail)
	}
}

// updateRetryWait: a check that failed on the way to the server (offline, timeout, a server fault, a cut-off download)
// is tried again after 10, 30, 60 minutes and then every 3 hours, not only at the next daily check. Everything else
// (a bad signature, a full disk, a file held by another program) would fail the same way again and waits for that.
func updateRetryWait(err error, fails int) (time.Duration, bool) {
	switch diag.Classify(err) {
	case diag.CodeOffline, diag.CodeTimeout, diag.CodeServerError, diag.CodeBadDownload:
	default:
		if !strings.Contains(err.Error(), "HTTP 5") { // a server fault answered to the manifest or a download
			return 0, false
		}
	}
	steps := []time.Duration{10 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour}
	return testknob.Millis("FOXSYNC_TEST_UPDATE_RETRY_MS", steps[min(fails, len(steps)-1)]), true
}

func exeStamp() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d/%d", fi.Size(), fi.ModTime().UnixNano())
}

// exeReplaced: this program's file is not the one that was started.
func (d *Daemon) exeReplaced() bool {
	now := exeStamp()
	return d.exeStamp != "" && now != "" && now != d.exeStamp
}

// checkOnly is the check while automatic installs are off: look, record "update available: X.Y.Z" (or clear it),
// install nothing.
func (d *Daemon) checkOnly(ctx context.Context, eff state.AutoUpdate) {
	if d.Opt.CheckUpdate == nil {
		return
	}
	latest, newer, err := d.Opt.CheckUpdate(ctx)
	switch {
	case err != nil && errors.Is(err, release.ErrPlaceholderKey):
		d.log("info", "self-update is disabled: the release signing key is not configured in this build")
		d.Opt.AutoUpdate = nil
	case err != nil:
		d.diagFailed(diag.StepUpdateCheck, err)
		d.log("warn", "update check failed", "err", err)
	case newer && d.exeReplaced():
		// a newer binary was installed meanwhile (`foxsync update`, a package): the note would be stale, and the
		// program-file watcher re-executes this daemon onto the new binary
	case newer:
		_ = d.St.SetPendingUpdate(&state.PendingUpdate{Version: latest, CheckedAt: time.Now().UnixMilli(), PolicyOff: eff.PolicyOff})
		if d.pendingLogged != latest {
			d.pendingLogged = latest
			d.log("info", "update available; not installed because automatic installs are off", "latest", latest, "source", eff.Source)
		}
	default:
		_ = d.St.SetPendingUpdate(nil)
		d.log("info", "update check", "result", "up to date ("+latest+")")
	}
}
