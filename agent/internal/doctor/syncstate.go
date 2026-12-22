package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"foxsync/internal/discover"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

// Something that waits is not broken by that: it is fine while there is a normal reason. These are the limits after
// which it is not. Everything they are measured from is a fact: when a file was changed, when the server got a version,
// when the browser last wrote its settings (it does so on closing), when a round last succeeded, when the computer woke.
const (
	waitLimit   = time.Hour        // longer than the check of a closed profile (30 min) and the push interval
	wakeGrace   = 45 * time.Minute // after the computer started or woke, for its first round
	lastSyncOld = 24 * time.Hour
	lastSyncBad = 72 * time.Hour
)

// syncRun is what the sync checks share.
type syncRun struct {
	lines  []logLine
	logged bool  // a log exists
	logErr error // it could not be read
	awake  time.Time
	limit  time.Duration
	cmp    map[string]comparison // mapping key -> the profile folder compared
}

// waiting: the first transfer waits for an open browser.
func (r *run) waiting(m state.Mapping) bool {
	in, _ := r.env.InUse(m.Path)
	return m.FirstTransfer != "" && in
}

// checkSync: group D, per linked profile and layer. The profile folder is compared with what was last synced, and that
// with the server's newest version.
func (r *run) checkSync(ctx context.Context, cfg *state.Config, maps []state.Mapping, s *session, o Options) {
	e := r.env
	why := ""
	switch {
	case cfg == nil:
		why = "foxsync's settings file cannot be read."
	case cfg.Server == "" || cfg.DeviceID == "":
		why = "this computer is not set up."
	case len(maps) == 0 && o.Profile != "" && len(cfg.Mappings) > 0:
		why = "no linked profile matches \"" + textsafe.Clean(o.Profile) + "\"."
	}
	if why != "" {
		for _, id := range []string{"sync.layer", "sync.last_success", "sync.recent_errors"} {
			r.unchecked(id, GSync, "", why)
		}
		return
	}
	if bad := e.St.DamagedFiles(); len(bad) > 0 {
		r.fail("sync.state_files", GSync, "", "foxsync cannot read its own state file(s): "+strings.Join(bad, ", ")+". What this computer has synced is not reliably known.",
			"Keep a copy of the foxsync data folder ("+e.St.Env.DataDir+"), then ask for help.")
	} else {
		r.pass("sync.state_files", GSync, "", "foxsync's own state files can be read.")
	}
	sr := &syncRun{cmp: map[string]comparison{}, limit: waitLimit}
	sr.lines, sr.logged, sr.logErr = readLog(e.St)
	sr.awake = awakeSince(sr.lines, e.BootTime())
	if push, _ := e.St.EffectiveIntervals(cfg, 0, 0); 3*push.Every > sr.limit {
		sr.limit = 3 * push.Every
	}

	heads := map[string]map[string]*string{}
	known := map[string]bool{}
	serverOK := s != nil && s.me != nil && s.profErr == nil
	if serverOK {
		for _, p := range s.profiles {
			heads[p.ID] = p.Heads
			known[p.ID] = true
		}
	}
	guard, _ := e.St.Guard() // a damaged file is reported by sync.state_files
	for _, m := range maps {
		sub := familyTitle(m)
		if fi, err := os.Stat(m.Path); err != nil || !fi.IsDir() {
			continue // profiles.folder_exists reports it
		}
		inUse, _ := e.InUse(m.Path)
		g, flagged := guard[m.Path]
		held := flagged && !g.Restored
		if held {
			r.warn("sync.held", GSync, sub, "Nothing of this profile syncs: it was opened by the other browser and waits to be repaired.", "Open the foxsync app and look at this profile.")
		}
		if m.FirstTransfer != "" {
			r.firstTransfer(sr, m, sub, inUse)
		}
		if m.BookmarksPending {
			r.warn("sync.bookmarks_pending", GSync, sub, "The synced bookmarks have not been written into this profile yet (the browser has not created its bookmark database).",
				"Open the profile once in "+browserTitle(m.Family)+" and close it again; foxsync fills the bookmarks in afterwards.")
		}
		if held || m.FirstTransfer != "" {
			continue // the checks above say what waits; there is nothing yet to compare
		}
		if !serverOK {
			r.unchecked("sync.layer", GSync, sub, "the server's state could not be read."+lastProblem(sr.lines, m, e.Now()))
			continue
		}
		if !known[m.LogicalID] {
			r.warn("sync.layer", GSync, sub, "The synced profile this folder is linked to no longer exists on the server.", "Run: foxsync notices")
			continue
		}
		c := r.compare(ctx, cfg, s, m)
		sr.cmp[m.Key()] = c
		if c.err != nil {
			r.unchecked("sync.layer", GSync, sub, "this profile's folder could not be compared ("+short(c.err)+")."+lastProblem(sr.lines, m, e.Now()))
			continue
		}
		for _, layer := range []string{"common", m.Family} {
			var head string
			if h := heads[m.LogicalID][layer]; h != nil {
				head = *h
			}
			r.layerState(ctx, s, sr, m, sub, layer, head, inUse)
		}
	}
	r.checkSkipped(sr, maps)
	r.checkQuota(sr, maps)
	r.checkLastSuccess(sr, maps)
	r.checkRecentErrors(sr, s, maps)
}

func (r *run) bgWords() string {
	if r.bg == bgStopped {
		return "is not running"
	}
	return "cannot be seen from here"
}

// closedSince is when the browser last wrote the profile's settings, which it does when it closes.
func closedSince(m state.Mapping) time.Time {
	name := "prefs.js"
	if discover.IsChromium(m.Family) {
		name = "Preferences"
	}
	if fi, err := os.Stat(filepath.Join(m.Path, name)); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

// overdue says whether something that has waited since then (zero: not known) has waited too long, and for how long.
// The wait cannot have begun before the computer woke, nor, for a closed browser, before it closed. However young the
// change, it is also too long when no round of the background sync has succeeded for that long.
func (r *run) overdue(sr *syncRun, m state.Mapping, inUse bool, since time.Time) (bool, time.Duration) {
	now := r.env.Now()
	if !inUse {
		if c := closedSince(m); c.After(since) {
			since = c
		}
	}
	var waited time.Duration
	if !since.IsZero() {
		if sr.awake.After(since) {
			since = sr.awake
		}
		waited = now.Sub(since)
	}
	if last := r.env.St.Time("sync", "device"); last > 0 {
		good := time.UnixMilli(last)
		if sr.awake.After(good) {
			good = sr.awake
		}
		if d := now.Sub(good); d > sr.limit && d > waited {
			waited = d
		}
	}
	return waited > sr.limit, waited
}

func (r *run) firstTransfer(sr *syncRun, m state.Mapping, sub string, inUse bool) {
	const id = "sync.first_transfer"
	word := map[string]string{state.TransferAdopt: "replace its files with the synced copy", state.TransferMerge: "merge with the synced copy"}[m.FirstTransfer]
	late, waited := r.overdue(sr, m, inUse, time.Time{})
	switch {
	case inUse:
		r.pass(id, GSync, sub, "Waiting for "+browserTitle(m.Family)+" to close, then foxsync will "+word+".")
	case r.bg != bgRunning:
		r.warn(id, GSync, sub, "Joining the synced profile is waiting, and the background sync "+r.bgWords()+".", "Run: foxsync sync")
	case late:
		r.warn(id, GSync, sub, "Joining the synced profile has been waiting for "+ago(waited)+" although "+browserTitle(m.Family)+" is closed."+lastProblem(sr.lines, m, r.env.Now()), "Run: foxsync sync, and read what it says.")
	default:
		r.pass(id, GSync, sub, "Joining the synced profile ("+word+") is due; the background sync does it at its next check.")
	}
}

// checkSkipped: files that cannot be read are not on the server, whatever the layers say.
func (r *run) checkSkipped(sr *syncRun, maps []state.Mapping) {
	const id = "sync.skipped_files"
	bad, looked, total := 0, 0, 0
	for _, m := range maps {
		if m.FirstTransfer == "" {
			total++
		}
		c, ok := sr.cmp[m.Key()]
		if !ok || c.err != nil {
			continue
		}
		looked++
		for _, layer := range []string{"common", m.Family} {
			if n := len(c.layers[layer].Skipped); n > 0 {
				bad++
				r.warn(id, GSync, familyTitle(m)+", "+layerWords(layer), itoaN(n)+" file(s) cannot be read and are left out, so the server has an older version of them or none.",
					"Run: foxsync status --changes, which names them; then repair their permissions or close whatever holds them.")
			}
		}
	}
	switch {
	case bad > 0 || len(maps) == 0:
	case looked < total:
		r.unchecked(id, GSync, "", "not every linked profile could be compared.")
	default:
		r.pass(id, GSync, "", "Every file that syncs could be read, or is held by the running browser.")
	}
}

// checkQuota: a usage limit of the account refused uploads (agent_too_old is install.too_old). It matters as long as
// something of a refused copy still waits, or cannot be checked.
func (r *run) checkQuota(sr *syncRun, maps []state.Mapping) {
	const id = "sync.quota"
	e := r.env
	n, err := e.St.RawQuotaNote()
	switch {
	case err != nil:
		r.unchecked(id, GSync, "", "the note about refused uploads cannot be read ("+short(err)+").")
		return
	case n == nil || n.Quota == "agent_too_old" || e.Now().Sub(time.UnixMilli(n.At)) > quotaNoteMax:
		r.pass(id, GSync, "", "No usage limit of the account is recorded as reached.")
		return
	}
	var refused []string
	for _, m := range maps {
		if len(n.Copies) > 0 && !slices.Contains(n.Copies, m.Key()) { // a note of an older version names no copy
			continue
		}
		c, ok := sr.cmp[m.Key()]
		waits := !ok || c.err != nil
		for _, l := range c.layers {
			waits = waits || l.Changed || l.Err != nil || len(l.Deferred)+len(l.Skipped) > 0
		}
		if waits {
			refused = append(refused, familyTitle(m))
		}
	}
	if len(refused) == 0 {
		r.pass(id, GSync, "", "A usage limit was reached earlier; nothing of what it refused is waiting any more.")
		return
	}
	sub := strings.Join(refused, ", ")
	msg := textsafe.Clean(n.Message)
	if msg == "" || len(msg) > 400 {
		msg = "A usage limit of this account was reached."
	}
	if e.Now().Before(time.UnixMilli(n.RetryAt).Add(quotaSlack)) {
		r.fail(id, GSync, sub, "Uploads are refused: "+msg, "Free space or wait, as the message says, then run: foxsync sync")
		return
	}
	r.warn(id, GSync, sub, "A usage limit was reached "+ago(e.Now().Sub(time.UnixMilli(n.At)))+" ago, and changes may still be waiting: "+msg, "Run: foxsync sync, and read what it says.")
}

// A note about a refusal is current until a while after the time of the next attempt.
const (
	quotaNoteMax = 25 * time.Hour
	quotaSlack   = 45 * time.Minute
)

func layerWords(layer string) string {
	if layer == "common" {
		return "shared settings and bookmarks"
	}
	return browserTitle(layer) + "-specific data"
}

// layerState is the verdict on one layer: what waits, and whether there is a normal reason for it.
func (r *run) layerState(ctx context.Context, s *session, sr *syncRun, m state.Mapping, sub, layer, head string, inUse bool) {
	e := r.env
	const id = "sync.layer"
	local := sr.cmp[m.Key()].layers[layer]
	browser := browserTitle(m.Family)
	sub = sub + ", " + layerWords(layer)
	base, err := e.St.Base(m.Key(), layer)
	if err != nil {
		r.fail(id, GSync, sub, "What this computer last synced cannot be read ("+short(err)+").", "Keep a copy of the foxsync data folder ("+e.St.Env.DataDir+"), then ask for help.")
		return
	}
	if local.Err != nil {
		r.unchecked(id, GSync, sub, "it could not be compared with what was last synced ("+short(local.Err)+")."+lastProblem(sr.lines, m, e.Now()))
		return
	}
	if head == "" && base != "" {
		r.warn(id, GSync, sub, "This computer synced this part before, but the server has no data for it now.", "Run: foxsync sync")
		return
	}
	// what was not compared is never "no changes"
	left := ""
	if n := len(local.Deferred); n > 0 {
		left += " " + itoaN(n) + " file(s) that " + browser + " holds were not checked."
	}
	if n := len(local.Skipped); n > 0 {
		left += " " + itoaN(n) + " file(s) cannot be read and were not checked."
	}
	behind := head != base
	if !local.Changed && !behind {
		switch {
		case len(local.Skipped) > 0 || (left != "" && !inUse):
			r.warn(id, GSync, sub, "Nothing else is waiting."+left, "Run: foxsync status --changes, which names them.")
		case left != "":
			r.pass(id, GSync, sub, "Nothing is waiting in what could be compared."+left)
		case head == "":
			r.pass(id, GSync, sub, "In sync: there is nothing to upload here.")
		default:
			r.pass(id, GSync, sub, "In sync: this computer has the server's newest version, and nothing here waits to go up.")
		}
		return
	}

	var what []string
	var late bool
	var waited time.Duration
	note := func(since time.Time) {
		l, d := r.overdue(sr, m, inUse, since)
		late, waited = late || l, max(waited, d)
	}
	if local.Changed {
		what = append(what, "changes made here are waiting to go up")
		if !behind || !inUse {
			note(local.Oldest)
		}
	}
	if behind {
		folded, ok := e.St.Folded(m.Key(), layer)
		switch {
		case ok && folded.Base == base:
			what = append(what, "a merge that was uploaded is waiting to be written here")
			if !inUse {
				_, at := e.St.FoldedModTime(m.Key(), layer)
				note(time.Unix(at, 0))
			}
		default:
			relation, since, err := r.relation(ctx, s, m, layer, base)
			if err != nil {
				r.unchecked(id, GSync, sub, "the server has a newer version, and how long it has been waiting could not be read ("+short(err)+").")
				return
			}
			what = append(what, relation)
			if !inUse {
				note(since)
			} else if local.Changed {
				note(local.Oldest)
			}
		}
	}
	msg := strings.Join(what, "; ") + "."
	msg = strings.ToUpper(msg[:1]) + msg[1:] + left
	switch {
	case e.St.UserPaused() || e.St.AccountPaused():
		r.pass(id, GSync, sub, msg+" It waits because syncing is paused.")
	case r.bg == bgStopped || (!inUse && r.bg != bgRunning):
		r.warn(id, GSync, sub, msg+" The background sync "+r.bgWords()+".", "Run: foxsync sync")
	case late:
		r.warn(id, GSync, sub, msg+" It has been waiting for "+ago(waited)+"."+lastProblem(sr.lines, m, e.Now()), "Run: foxsync sync, and read what it says.")
	case inUse && !local.Changed:
		r.pass(id, GSync, sub, msg+" That is done when "+browser+" closes.")
	case inUse && behind:
		r.pass(id, GSync, sub, msg+" The background sync uploads while "+browser+" runs, and brings the rest in when it closes.")
	case inUse:
		r.pass(id, GSync, sub, msg+" The background sync uploads at its next push.")
	default:
		r.pass(id, GSync, sub, msg+" The background sync does it at its next check.")
	}
}

// relation says how this computer's base stands to the server's history (n newer versions, or "history differs") and
// since when there has been something newer than the base.
func (r *run) relation(ctx context.Context, s *session, m state.Mapping, layer, base string) (string, time.Time, error) {
	cctx, cancel := context.WithTimeout(ctx, r.env.CallTimeout)
	defer cancel()
	snaps, err := s.client.ListSnapshots(cctx, m.LogicalID, layer, 100)
	if err != nil {
		return "", time.Time{}, err
	}
	if len(snaps) == 0 {
		return "", time.Time{}, errors.New("the server listed no versions")
	}
	at := func(i int) time.Time { return time.UnixMilli(snaps[i].CreatedAt) }
	for i, sn := range snaps {
		if sn.ID == base && i > 0 {
			if i == 1 {
				return "the server has 1 newer version", at(0), nil
			}
			return "the server has " + itoaN(i) + " newer versions", at(i - 1), nil
		}
	}
	if base == "" {
		return "the server has data this computer has not brought in", at(len(snaps) - 1), nil
	}
	return "the server's history has moved on (both sides changed)", at(len(snaps) - 1), nil
}

func (r *run) checkLastSuccess(sr *syncRun, maps []state.Mapping) {
	e := r.env
	const id = "sync.last_success"
	if len(maps) == 0 {
		r.pass(id, GSync, "", "Nothing is linked, so there is nothing to have synced.")
		return
	}
	if e.St.UserPaused() || e.St.AccountPaused() {
		r.pass(id, GSync, "", "Syncing is paused, so no sync is expected.")
		return
	}
	allWaiting := true
	for _, m := range maps {
		allWaiting = allWaiting && r.waiting(m)
	}
	if allWaiting {
		r.pass(id, GSync, "", "No sync is expected yet: the first transfer waits for the browser to close.")
		return
	}
	t := e.St.Time("sync", "device")
	if t == 0 {
		r.warn(id, GSync, "", "No sync has finished on this computer yet.", "Run: foxsync sync")
		return
	}
	age := e.Now().Sub(time.UnixMilli(t))
	said := "The last successful sync of any profile was " + ago(age) + " ago."
	switch {
	case age < -5*time.Minute:
		r.warn(id, GSync, "", "The last successful sync is dated in the future, so the clock was changed and its age is not known.", "Run: foxsync sync")
	case age <= lastSyncOld:
		r.pass(id, GSync, "", said)
	case r.bg != bgStopped && !sr.awake.IsZero() && e.Now().Sub(sr.awake) < wakeGrace:
		r.pass(id, GSync, "", said+" The computer started or woke "+ago(e.Now().Sub(sr.awake))+" ago, so the next sync is still due.")
	case age > lastSyncBad && !(r.bg != bgRunning && r.env.OptedOut()):
		r.fail(id, GSync, "", said, "Run: foxsync sync, and read what it says.")
	default:
		r.warn(id, GSync, "", said, "Run: foxsync sync")
	}
}

func ago(d time.Duration) string {
	switch {
	case d < 90*time.Second:
		return "a minute"
	case d < 90*time.Minute:
		return itoaN(int(d/time.Minute)) + " minutes"
	case d < 48*time.Hour:
		return itoaN(int(d/time.Hour)) + " hours"
	}
	return itoaN(int(d/(24*time.Hour))) + " days"
}

// Failures of things that comparing a profile cannot see. Each is over as soon as doctor itself got the same from the
// server in this run.
var unseen = map[string]string{
	"key lookup failed": "server", "key refresh failed": "server", "cannot open engine": "server",
	"variant report failed": "server", "base report failed": "server",
	"sync settings check failed": "server", "the account of this device is disabled": "server",
	"update check failed": "update",
}

func (r *run) checkRecentErrors(sr *syncRun, s *session, maps []state.Mapping) {
	e := r.env
	const id = "sync.recent_errors"
	switch {
	case sr.logErr != nil:
		r.unchecked(id, GSync, "", "the background sync's log cannot be read ("+short(sr.logErr)+").")
		return
	case !sr.logged && len(maps) > 0 && r.bg != bgRunning && e.OptedOut():
		r.pass(id, GSync, "", "You removed the background sync on purpose, and it left no log to look through.")
		return
	case !sr.logged && len(maps) > 0:
		r.unchecked(id, GSync, "", "there is no log of the background sync, so it has not run here.")
		return
	}
	proven := map[string]bool{"server": s != nil && s.me != nil, "update": false}
	if s != nil && s.fetch != nil {
		_, err := s.assessment(e)
		a := s.updateAnswer(err)
		proven["update"] = s.manifest != nil || a == updOK || a == updNone
	}
	var parts []string
	for _, l := range sr.lines {
		if !isProblem(l, e.Now()) {
			continue
		}
		for prefix, by := range unseen {
			if strings.HasPrefix(l.msg, prefix) && !proven[by] {
				if p := "\"" + shortMsg(l.msg) + "\""; !slices.Contains(parts, p) && len(parts) < 3 {
					parts = append(parts, p)
				}
			}
		}
	}
	if len(parts) == 0 {
		r.pass(id, GSync, "", "The background sync's log shows nothing wrong that this run could not check for itself.")
		return
	}
	r.warn(id, GSync, "", "The background sync logged problems that doctor could not check for itself just now: "+strings.Join(parts, ", ")+".",
		"Run: foxsync status, and see the log in the foxsync data folder (daemon.log).")
}
