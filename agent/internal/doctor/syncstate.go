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

// A layer that waits is not broken: a browser that holds the profile open delays what is applied, a merge that was
// already uploaded finishes when the browser closes. How long a wait may last before it is a warning:
const (
	foldedStale = 30 * time.Minute // merge uploaded, browser closed, still not applied
	behindStale = time.Hour        // the server has had something newer this long, browser closed
	wakeGrace   = 45 * time.Minute // longer than the closed-profile check of the background sync (30 min) // after the computer started or woke, for its first round
	lastSyncOld = 24 * time.Hour
	lastSyncBad = 72 * time.Hour
)

// syncRun is what the sync checks share.
type syncRun struct {
	lines  []logLine
	logged bool  // a log exists
	logErr error // it could not be read
	awake  time.Time
	stuck  map[string]string // mapping key -> why this profile's syncing is known not to work
}

// waiting: the first transfer waits for an open browser.
func (r *run) waiting(m state.Mapping) bool {
	in, _ := r.env.InUse(m.Path)
	return m.FirstTransfer != "" && in
}

// checkSync: group D, per linked profile and layer. It only reads the state files and the server's heads; it does not
// stage the profile folder, so "this computer has edits it has not uploaded yet" is not looked for, and no message
// claims it.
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
	sr := &syncRun{stuck: map[string]string{}}
	sr.lines, sr.logged, sr.logErr = readLog(e.St)
	sr.awake = awakeSince(sr.lines, e.BootTime())
	variants := map[string]int{}
	for _, m := range cfg.Mappings {
		variants[m.LogicalID]++
	}
	guard, _ := e.St.Guard() // a damaged file is reported by sync.state_files
	for _, m := range maps {
		if g, ok := guard[m.Path]; ok && !g.Restored {
			sr.stuck[m.Key()] = "syncing of this profile is on hold, because the other browser opened it"
		} else if len(profileProblems(sr.lines, m, variants[m.LogicalID], e.Now().Add(-24*time.Hour), recorded(r.env.St, m, r.env.Now()))) > 0 {
			sr.stuck[m.Key()] = "the last attempts to sync this profile failed, so changes made here may not be uploaded"
		}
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
	for _, m := range maps {
		sub := familyTitle(m)
		if fi, err := os.Stat(m.Path); err != nil || !fi.IsDir() {
			continue // profiles.folder_exists reports it
		}
		inUse, _ := e.InUse(m.Path)
		if g, ok := guard[m.Path]; ok && !g.Restored {
			r.warn("sync.held", GSync, sub, "Nothing of this profile syncs: it was opened by the other browser and waits to be repaired.", "Open the foxsync app and look at this profile.")
		}
		if m.FirstTransfer != "" {
			word := map[string]string{state.TransferAdopt: "replace its files with the synced copy", state.TransferMerge: "merge with the synced copy"}[m.FirstTransfer]
			switch stuck := sr.stuck[m.Key()]; {
			case stuck != "":
				r.warn("sync.first_transfer", GSync, sub, "Joining the synced profile is waiting, and "+stuck+".", "Run: foxsync sync")
			case inUse:
				r.pass("sync.first_transfer", GSync, sub, "Waiting for "+browserTitle(m.Family)+" to close, then foxsync will "+word+".")
			case r.bg == bgRunning:
				r.pass("sync.first_transfer", GSync, sub, "Joining the synced profile ("+word+") is due; the background sync does it at its next check.")
			default:
				r.warn("sync.first_transfer", GSync, sub, "Joining the synced profile is waiting, and the background sync "+r.bgWords()+".", "Run: foxsync sync")
			}
		}
		if m.BookmarksPending {
			r.warn("sync.bookmarks_pending", GSync, sub, "The synced bookmarks have not been written into this profile yet (the browser has not created its bookmark database).",
				"Open the profile once in "+browserTitle(m.Family)+" and close it again; foxsync fills the bookmarks in afterwards.")
		}
		if !serverOK {
			r.unchecked("sync.layer", GSync, sub, "the server's state could not be read.")
			continue
		}
		if !known[m.LogicalID] {
			r.warn("sync.layer", GSync, sub, "The synced profile this folder is linked to no longer exists on the server.", "Run: foxsync notices")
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
	r.checkSkipped(maps)
	r.checkQuota(sr, maps, variants)
	r.checkLastSuccess(sr, maps)
	r.checkRecentErrors(sr, cfg, maps, variants, o)
}

func (r *run) bgWords() string {
	if r.bg == bgStopped {
		return "is not running"
	}
	return "cannot be seen from here"
}

// checkSkipped: files the last snapshot could not read are not on the server, whatever the layers say.
func (r *run) checkSkipped(maps []state.Mapping) {
	const id = "sync.skipped_files"
	bad := 0
	for _, m := range maps {
		for _, layer := range []string{"common", m.Family} {
			sub := familyTitle(m) + ", " + layerWords(layer)
			lines, err := r.env.St.SkippedRead(m.Key(), layer)
			if err != nil {
				bad++
				r.unchecked(id, GSync, sub, "the list of files left out cannot be read ("+short(err)+").")
				continue
			}
			if len(lines) > 0 {
				bad++
				r.warn(id, GSync, sub, itoaN(len(lines))+" file(s) cannot be read and are left out, so the server has an older version of them or none.",
					"Run: foxsync status, which names them; then repair their permissions or close whatever holds them.")
			}
		}
	}
	if bad == 0 && len(maps) > 0 {
		r.pass(id, GSync, "", "The last uploads left no file out.")
	}
}

// checkQuota: a usage limit of the account stops uploads (agent_too_old is install.too_old).
func (r *run) checkQuota(sr *syncRun, maps []state.Mapping, variants map[string]int) {
	const id = "sync.quota"
	e := r.env
	none := func() { r.pass(id, GSync, "", "No usage limit of the account is recorded as reached.") }
	n, err := e.St.RawQuotaNote()
	switch {
	case err != nil:
		r.unchecked(id, GSync, "", "the note about refused uploads cannot be read ("+short(err)+").")
		return
	case n == nil || n.Quota == "agent_too_old" || e.Now().Sub(time.UnixMilli(n.At)) > quotaNoteMax:
		none()
		return
	}
	// the copies that were refused and have not got through since (a note of an older version names none)
	var refused []string
	for _, m := range maps {
		if !slices.Contains(n.Copies, m.Key()) {
			continue
		}
		f := failure{kind: fQuota, at: time.UnixMilli(n.At), line: -1, profile: m.LogicalID, family: m.Family}
		ok := recorded(e.St, m, e.Now())
		for _, s := range successes(sr.lines) {
			s.line = -1 // the note is not a line of the log: compare by time
			ok = append(ok, s)
		}
		if !ended(f, ok, variants[m.LogicalID]) {
			refused = append(refused, familyTitle(m))
		}
	}
	if len(n.Copies) > 0 && len(refused) == 0 {
		none()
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
	// the background sync would have asked again by now and written a new note if it had been refused again
	r.warn(id, GSync, sub, "A usage limit was reached "+ago(e.Now().Sub(time.UnixMilli(n.At)))+" ago; whether it still applies is not known: "+msg, "Run: foxsync sync, and read what it says.")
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

func (r *run) layerState(ctx context.Context, s *session, sr *syncRun, m state.Mapping, sub, layer, head string, inUse bool) {
	e := r.env
	const id = "sync.layer"
	base, err := e.St.Base(m.Key(), layer)
	what := layerWords(layer)
	browser := browserTitle(m.Family)
	sub = sub + ", " + what
	if err != nil {
		r.fail(id, GSync, sub, "What this computer last synced cannot be read ("+short(err)+").", "Keep a copy of the foxsync data folder ("+e.St.Env.DataDir+"), then ask for help.")
		return
	}
	folded, hasFolded := e.St.Folded(m.Key(), layer)
	// ok is a pass, unless this profile's syncing is known not to work
	ok := func(msg string) {
		if stuck := sr.stuck[m.Key()]; stuck != "" {
			r.warn(id, GSync, sub, msg+" But "+stuck+".", "Run: foxsync sync, and read what it says.")
			return
		}
		r.pass(id, GSync, sub, msg)
	}
	switch {
	case head == "" && base == "":
		ok("Nothing has been uploaded yet; the first upload happens by itself at the next background sync.")
	case head == "" && base != "":
		r.warn(id, GSync, sub, "This computer synced this part before, but the server has no data for it now.", "Run: foxsync sync")
	case base == head:
		ok("This computer has the server's newest version (changes made here are not compared).")
	case hasFolded && folded.Base == base:
		_, at := e.St.FoldedModTime(m.Key(), layer)
		if inUse {
			ok("Waiting for " + browser + " to close: this computer's changes are already merged on the server; the merged result is written into the profile when it closes.")
		} else if e.Now().Sub(time.Unix(at, 0)) < foldedStale {
			ok("A merge was uploaded and is about to be written into the profile (the browser is closed).")
		} else {
			r.warn(id, GSync, sub, "A merge was uploaded long ago and still has not been written into the profile, although "+browser+" is closed.", "Run: foxsync sync")
		}
	case base == "" && inUse:
		ok("Waiting for " + browser + " to close, then the synced data is brought in.")
	case base == "" && r.bg != bgRunning:
		r.warn(id, GSync, sub, "The synced data has not been brought in, and the background sync "+r.bgWords()+".", "Run: foxsync sync")
	default: // the server's head is not this computer's base: behind, or both changed
		relation, since, err := r.relation(ctx, s, m, layer, base)
		synced := max(e.St.Time("push", m.Key()), e.St.Time("apply", m.Key()))
		switch {
		case err != nil:
			r.unchecked(id, GSync, sub, "the server has a newer version, and how long it has been waiting could not be read ("+short(err)+").")
			return
		case inUse:
			ok("Waiting for " + browser + " to close: " + relation + "; it is applied when the browser closes.")
			return
		}
		if closed := lastFinalSync(sr.lines, m); closed.After(since) {
			since = closed // until then the browser was open and nothing could be applied
		}
		if sr.awake.After(since) {
			since = sr.awake // the computer could not have applied it while it was off or asleep
		}
		age := e.Now().Sub(since)
		// a profile that never synced anything here may simply have been linked just now
		newHere := base == "" && synced == 0
		switch {
		case r.bg != bgRunning:
			r.warn(id, GSync, sub, "This computer is behind: "+relation+", and the background sync "+r.bgWords()+".", "Run: foxsync sync")
		case age > behindStale && !newHere:
			r.warn(id, GSync, sub, "This computer has been behind for "+ago(age)+": "+relation+", although "+browser+" is closed.", "Run: foxsync sync, and read what it says.")
		case base == "":
			ok("The synced data has not been brought in yet; the background sync does it at its next check.")
		default:
			ok(relation + "; the background sync applies it at its next check.")
		}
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
	case r.justWoke(sr):
		r.pass(id, GSync, "", said+" The computer started or woke "+ago(e.Now().Sub(sr.awake))+" ago, so the next sync is still due.")
	case age > lastSyncBad && !(r.bg != bgRunning && r.env.OptedOut()):
		r.fail(id, GSync, "", said, "Run: foxsync sync, and read what it says.")
	default:
		r.warn(id, GSync, "", said, "Run: foxsync sync")
	}
}

// justWoke: the computer started or woke a moment ago and nothing has gone wrong since.
func (r *run) justWoke(sr *syncRun) bool {
	if r.bg == bgStopped || sr.awake.IsZero() || r.env.Now().Sub(sr.awake) >= wakeGrace || sr.logErr != nil {
		return false
	}
	for _, l := range sr.lines {
		if l.at.After(sr.awake) && (l.level == "warn" || l.level == "error") && !isWaiting(l.msg) && !l.network {
			return false
		}
	}
	return true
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

// checkRecentErrors reports the warnings and errors of the last 24 hours that were not got over: for a linked profile,
// no later success line of that same profile; for the rest, no later good sync of anything. Each message once.
func (r *run) checkRecentErrors(sr *syncRun, cfg *state.Config, maps []state.Mapping, variants map[string]int, o Options) {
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
	day := e.Now().Add(-24 * time.Hour)
	seen := map[string]int{}
	var order []string
	add := func(prefix string, ps []problem) {
		for _, p := range ps {
			k := prefix + "\"" + p.msg + "\""
			if seen[k] == 0 {
				order = append(order, k)
			}
			seen[k]++
		}
	}
	var good []success
	if at := time.UnixMilli(e.St.Time("check", "device")); !at.After(e.Now()) {
		good = append(good, success{kind: okContact, at: at, line: -1})
	}
	for _, m := range maps {
		g := recorded(e.St, m, e.Now())
		good = append(good, g...)
		add(familyTitle(m)+": ", profileProblems(sr.lines, m, variants[m.LogicalID], day, g))
	}
	add("", generalProblems(sr.lines, cfg.Mappings, day, good))
	if len(order) == 0 {
		r.pass(id, GSync, "", "The background sync logged no problem that it has not got over.")
		return
	}
	var parts []string
	for _, k := range order {
		if len(parts) == 3 {
			break
		}
		if seen[k] > 1 {
			parts = append(parts, k+" (x"+itoaN(seen[k])+")")
		} else {
			parts = append(parts, k)
		}
	}
	more := ""
	if len(order) > 3 {
		more = " and " + itoaN(len(order)-3) + " more"
	}
	r.warn(id, GSync, "", "The background sync logged "+itoaN(len(order))+" kind(s) of problem it has not got over: "+strings.Join(parts, ", ")+more+".",
		"Run: foxsync status, and see the log in the foxsync data folder (daemon.log).")
}
