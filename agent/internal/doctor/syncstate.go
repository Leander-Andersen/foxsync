package doctor

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

// Something that waits is not broken by that: it is fine while there is a normal reason. These are the limits after
// which it is not. They are measured from when a push or sync of that profile copy last went through, and from no earlier
// than the computer started or woke and a pause ended. File times say nothing about that and are not used.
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
	since  time.Time // awake, or the end of a pause when that is later: nothing has waited from before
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
	push, poll := e.St.EffectiveIntervals(cfg, 0, 0)
	sr.limit = max(sr.limit, 3*push.Every, 3*poll.Every)
	sr.since = sr.awake
	if t := time.UnixMilli(e.St.Time("resume", "device")); t.After(sr.since) && e.St.Time("resume", "device") > 0 {
		sr.since = t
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
		for _, layer := range []string{"common", m.Family, "mapped"} {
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

// overdue says whether something of this copy that waits has waited too long: no push or sync of it has gone through
// for longer than the limit. known is false when none is recorded, or only one in the future (the clock was changed).
func (r *run) overdue(sr *syncRun, m state.Mapping) (late bool, waited time.Duration, known bool) {
	last := r.env.St.Time("sync", m.Key())
	good := time.UnixMilli(last)
	if last <= 0 || good.Sub(r.env.Now()) > 5*time.Minute {
		return false, 0, false
	}
	if sr.since.After(good) {
		good = sr.since
	}
	waited = r.env.Now().Sub(good)
	return waited > sr.limit, waited, true
}

// unrecorded is said when nothing tells how long something has been waiting.
const unrecorded = "no successful push or sync of this profile is recorded here yet, so how long this has been waiting is not known."

func (r *run) firstTransfer(sr *syncRun, m state.Mapping, sub string, inUse bool) {
	const id = "sync.first_transfer"
	word := map[string]string{state.TransferAdopt: "replace its files with the synced copy", state.TransferMerge: "merge with the synced copy"}[m.FirstTransfer]
	late, waited, known := r.overdue(sr, m)
	switch {
	case inUse:
		r.pass(id, GSync, sub, "Waiting for "+browserTitle(m.Family)+" to close, then foxsync will "+word+".")
	case r.bg != bgRunning:
		r.warn(id, GSync, sub, "Joining the synced profile is waiting, and the background sync "+r.bgWords()+".", "Run: foxsync sync")
	case !known:
		r.noRound(id, sub, unrecorded+" Joining the synced profile is due.", lastProblem(sr.lines, m, r.env.Now()))
	case late:
		r.warn(id, GSync, sub, "Joining the synced profile has been waiting for "+ago(waited)+" although "+browserTitle(m.Family)+" is closed."+lastProblem(sr.lines, m, r.env.Now()), "Run: foxsync sync, and read what it says.")
	default:
		r.pass(id, GSync, sub, "Joining the synced profile ("+word+") is due; the background sync does it at its next check.")
	}
}

// noRound is the result for something that waits without any recorded round. problem is the last one the log names.
func (r *run) noRound(id, sub, why, problem string) {
	r.unchecked(id, GSync, sub, why+problem)
	if problem == "" {
		r.young = append(r.young, r.out[len(r.out)-1])
	}
}

// hintNoRound: when a missing round is all there is, there is no "problem above" to fix.
func (r *run) hintNoRound() {
	other := 0
	for _, x := range r.out {
		if x.Status != Pass && !slices.Contains(r.young, x) {
			other++
		}
	}
	if other > 0 {
		return
	}
	for _, x := range r.young {
		x.Fix = "Wait a few minutes, or run: foxsync sync"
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
		if n := len(c.notes); n > 0 {
			said := textsafe.Clean(strings.Join(c.notes[:min(n, 3)], "; "))
			if n > 3 {
				said += "; and " + itoaN(n-3) + " more"
			}
			r.pass("sync.unsynced_extensions", GSync, familyTitle(m), "For information: "+said+".")
		}
		var big []string
		for _, layer := range []string{"common", m.Family, "mapped"} {
			big = append(big, c.layers[layer].TooLarge...)
		}
		if n := len(big); n > 0 {
			bad++
			slices.Sort(big)
			said := textsafe.Clean(strings.Join(big[:min(n, 3)], ", "))
			if n > 3 {
				said += " and " + itoaN(n-3) + " more"
			}
			r.warn(id, GSync, familyTitle(m), "Too large to sync: "+said+". "+itoaN(n)+" file(s) stay on this computer only; the synced copy keeps what it had of them, or has none.",
				"Nothing is broken. foxsync leaves them as they are here; a file is synced again once it is under the limit.")
		}
		if n := len(c.warnings); n > 0 {
			bad++
			said := textsafe.Clean(strings.Join(c.warnings[:min(n, 3)], "; "))
			if n > 3 {
				said += "; and " + itoaN(n-3) + " more"
			}
			r.warn(id, GSync, familyTitle(m), "Not everything here is synced as it is: "+said+".", "Run: foxsync push, which says the same; the synced copy keeps what it had of these.")
		}
		for _, layer := range []string{"common", m.Family, "mapped"} {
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
	if !n.Passed && e.Now().Before(time.UnixMilli(n.RetryAt).Add(quotaSlack)) {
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
	folded, merged := e.St.Folded(m.Key(), layer)
	merged = merged && folded.Base == base
	behind := head != base || merged && head != "" // on an unchanged head too (DESIGN section 60)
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
	if local.Changed {
		what = append(what, "changes made here are waiting to go up")
	}
	if behind {
		switch {
		case merged:
			what = append(what, "a merge that was uploaded is waiting to be written here")
		default:
			relation, err := r.relation(ctx, s, m, layer, base)
			if err != nil {
				r.unchecked(id, GSync, sub, "the server has a newer version, and how it stands to this computer's could not be read ("+short(err)+").")
				return
			}
			what = append(what, relation)
		}
	}
	late, waited, known := r.overdue(sr, m)
	msg := strings.Join(what, "; ") + "."
	msg = strings.ToUpper(msg[:1]) + msg[1:] + left
	switch {
	case e.St.UserPaused() || e.St.AccountPaused():
		r.pass(id, GSync, sub, msg+" It waits because syncing is paused.")
	case r.bg == bgStopped || (!inUse && r.bg != bgRunning):
		r.warn(id, GSync, sub, msg+" The background sync "+r.bgWords()+".", "Run: foxsync sync")
	case !known:
		r.noRound(id, sub, unrecorded+" "+msg, lastProblem(sr.lines, m, e.Now()))
	case late:
		r.warn(id, GSync, sub, msg+" No push or sync of this profile has gone through for "+ago(waited)+"."+lastProblem(sr.lines, m, e.Now()), "Run: foxsync sync, and read what it says.")
	case inUse && slices.ContainsFunc(e.St.SelfChanges(m.Key(), layer), func(c state.SelfChange) bool { return c.Until != 0 }):
		r.pass(id, GSync, sub, msg+" Something that keeps changing by itself is uploaded less often: foxsync status says what and when. It goes at once when "+browser+" closes.")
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
func (r *run) relation(ctx context.Context, s *session, m state.Mapping, layer, base string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, r.env.CallTimeout)
	defer cancel()
	snaps, err := s.client.ListSnapshots(cctx, m.LogicalID, layer, 100)
	if err != nil {
		return "", err
	}
	if len(snaps) == 0 {
		return "", errors.New("the server listed no versions")
	}
	for i, sn := range snaps {
		if sn.ID == base && i > 0 {
			if i == 1 {
				return "the server has 1 newer version", nil
			}
			return "the server has " + itoaN(i) + " newer versions", nil
		}
	}
	if base == "" {
		return "the server has data this computer has not brought in", nil
	}
	return "the server's history has moved on (both sides changed)", nil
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
