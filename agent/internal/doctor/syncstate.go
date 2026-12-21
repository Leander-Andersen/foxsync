package doctor

import (
	"context"
	"os"
	"strings"
	"time"

	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

// A layer that waits is not broken: a browser that holds the profile open delays what is applied, a merge that was
// already uploaded finishes when the browser closes. How long a wait may last before it is a warning:
const (
	foldedStale = 30 * time.Minute // merge uploaded, browser closed, still not applied
	lastSyncOld = 24 * time.Hour
	lastSyncBad = 72 * time.Hour
)

// checkSync: group D, per linked profile and layer. It only reads the state files and the server's heads; it does not
// stage the profile folder, so "this computer has edits it has not uploaded yet" is not looked for (the background sync
// uploads them within its interval).
func (r *run) checkSync(ctx context.Context, cfg *state.Config, maps []state.Mapping, s *session) {
	e := r.env
	if cfg == nil || cfg.Server == "" || cfg.DeviceID == "" {
		r.unchecked("sync.layer", GSync, "", "this computer is not set up.")
		r.unchecked("sync.last_success", GSync, "", "this computer is not set up.")
		r.unchecked("sync.recent_errors", GSync, "", "this computer is not set up.")
		return
	}
	heads := map[string]map[string]*string{}
	known := map[string]bool{}
	if s != nil && s.profErr == nil && s.me != nil {
		for _, p := range s.profiles {
			heads[p.ID] = p.Heads
			known[p.ID] = true
		}
	}
	serverOK := s != nil && s.me != nil && s.profErr == nil
	for _, m := range maps {
		sub := nameOf(m) + " (" + browserTitle(m.Family) + ")"
		exists := false
		if fi, err := os.Stat(m.Path); err == nil && fi.IsDir() {
			exists = true
		}
		if !exists {
			continue // profiles.folder_exists reports it
		}
		inUse, _ := e.InUse(m.Path)
		if m.FirstTransfer != "" {
			word := map[string]string{state.TransferAdopt: "replace its files with the synced copy", state.TransferMerge: "merge with the synced copy"}[m.FirstTransfer]
			if inUse {
				r.pass("sync.first_transfer", GSync, sub, "Waiting for "+browserTitle(m.Family)+" to close, then foxsync will "+word+".")
			} else if r.bgUp {
				r.pass("sync.first_transfer", GSync, sub, "Joining the synced profile ("+word+") is due; the background sync does it at its next check.")
			} else {
				r.warn("sync.first_transfer", GSync, sub, "Joining the synced profile is waiting, and the background sync is not running.", "Run: foxsync sync")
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
			r.layerState(ctx, s, m, sub, layer, head, inUse)
		}
	}
	r.checkLastSuccess(cfg, maps)
	r.checkRecentErrors(cfg)
}

func layerWords(layer string) string {
	if layer == "common" {
		return "shared settings and bookmarks"
	}
	return browserTitle(layer) + "-specific data"
}

func (r *run) layerState(ctx context.Context, s *session, m state.Mapping, sub, layer, head string, inUse bool) {
	e := r.env
	const id = "sync.layer"
	base, _ := e.St.Base(m.Key(), layer)
	what := layerWords(layer)
	browser := browserTitle(m.Family)
	folded, hasFolded := e.St.Folded(m.Key(), layer)
	sub = sub + ", " + what
	switch {
	case head == "" && base == "":
		r.pass(id, GSync, sub, "Nothing has been uploaded yet; the first upload happens by itself at the next background sync.")
	case head == "" && base != "":
		r.warn(id, GSync, sub, "This computer synced this part before, but the server has no data for it now.", "Run: foxsync sync")
	case base == head:
		r.pass(id, GSync, sub, "In sync with the server.")
	case hasFolded && folded.Base == base:
		_, at := e.St.FoldedModTime(m.Key(), layer)
		if inUse {
			r.pass(id, GSync, sub, "Waiting for "+browser+" to close: this computer's changes are already merged on the server; the merged result is written into the profile when it closes.")
		} else if e.Now().Sub(time.Unix(at, 0)) < foldedStale {
			r.pass(id, GSync, sub, "A merge was uploaded and is about to be written into the profile (the browser is closed).")
		} else {
			r.warn(id, GSync, sub, "A merge was uploaded long ago and still has not been written into the profile, although "+browser+" is closed.", "Run: foxsync sync")
		}
	case base == "":
		switch {
		case inUse:
			r.pass(id, GSync, sub, "Waiting for "+browser+" to close, then the synced data is brought in.")
		case r.bgUp:
			r.pass(id, GSync, sub, "The synced data has not been brought in yet; the background sync does it at its next check.")
		default:
			r.warn(id, GSync, sub, "The synced data has not been brought in, and the background sync is not running.", "Run: foxsync sync")
		}
	default: // the server's head is not this computer's base: behind, or both changed
		relation := r.relation(ctx, s, m, layer, base)
		switch {
		case inUse:
			r.pass(id, GSync, sub, "Waiting for "+browser+" to close: "+relation+"; it is applied when the browser closes.")
		case r.bgUp:
			r.pass(id, GSync, sub, relation+"; the background sync applies it at its next check.")
		default:
			r.warn(id, GSync, sub, "This computer is behind: "+relation+", and the background sync is not running.", "Run: foxsync sync")
		}
	}
}

// relation says how this computer's base stands to the server's history: n newer versions, or "history differs".
func (r *run) relation(ctx context.Context, s *session, m state.Mapping, layer, base string) string {
	cctx, cancel := context.WithTimeout(ctx, r.env.CallTimeout)
	defer cancel()
	snaps, err := s.client.ListSnapshots(cctx, m.LogicalID, layer, 100)
	if err != nil {
		return "the server has a newer version"
	}
	for i, sn := range snaps {
		if sn.ID == base {
			if i == 1 {
				return "the server has 1 newer version"
			}
			if i > 1 {
				return "the server has " + itoaN(i) + " newer versions"
			}
		}
	}
	return "the server's history has moved on (both sides changed)"
}

func (r *run) checkLastSuccess(cfg *state.Config, maps []state.Mapping) {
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
	t := e.St.Time("sync", "device")
	if t == 0 {
		r.warn(id, GSync, "", "No sync has finished on this computer yet.", "Run: foxsync sync")
		return
	}
	age := e.Now().Sub(time.UnixMilli(t))
	switch {
	case age > lastSyncBad:
		r.fail(id, GSync, "", "The last successful sync was "+ago(age)+" ago.", "Run: foxsync sync, and read what it says.")
	case age > lastSyncOld:
		r.warn(id, GSync, "", "The last successful sync was "+ago(age)+" ago.", "Run: foxsync sync")
	default:
		r.pass(id, GSync, "", "The last successful sync was "+ago(age)+" ago.")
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

// checkRecentErrors reads the background sync's own log (key=value lines without profile contents): warnings and errors
// of the last 24 hours that came after the last sync that finished well (a problem that a later sync got over is
// history, not news), each message once.
func (r *run) checkRecentErrors(cfg *state.Config) {
	e := r.env
	const id = "sync.recent_errors"
	lines := e.St.TailLog(400)
	since := e.Now().Add(-24 * time.Hour)
	if t := e.St.Time("sync", "device"); t > 0 {
		if ok := time.UnixMilli(t); ok.After(since) {
			since = ok
		}
	}
	seen := map[string]int{}
	var order []string
	for _, l := range lines {
		ts, err := time.Parse(time.RFC3339, logField(l, "ts"))
		if err != nil || !ts.After(since) {
			continue
		}
		if lv := logField(l, "level"); lv != "warn" && lv != "error" {
			continue
		}
		msg := textsafe.Clean(logField(l, "msg"))
		if len(msg) > 100 {
			msg = msg[:100] + "..."
		}
		if seen[msg] == 0 {
			order = append(order, msg)
		}
		seen[msg]++
	}
	if len(order) == 0 {
		r.pass(id, GSync, "", "The background sync logged no problems since its last good sync.")
		return
	}
	var parts []string
	for _, m := range order {
		if len(parts) == 3 {
			break
		}
		n := ""
		if seen[m] > 1 {
			n = " (x" + itoaN(seen[m]) + ")"
		}
		parts = append(parts, "\""+m+"\""+n)
	}
	more := ""
	if len(order) > 3 {
		more = " and " + itoaN(len(order)-3) + " more"
	}
	r.warn(id, GSync, "", "The background sync logged "+itoaN(len(order))+" kind(s) of problem since its last good sync: "+strings.Join(parts, ", ")+more+".", "Run: foxsync status, and see the log in the foxsync data folder (daemon.log).")
}

// logField reads key=value (plain or double-quoted) from a log line.
func logField(line, key string) string {
	k := " " + key + "="
	i := strings.Index(" "+line, k)
	if i < 0 {
		return ""
	}
	rest := (" " + line)[i+len(k):]
	if strings.HasPrefix(rest, `"`) {
		if j := strings.Index(rest[1:], `"`); j >= 0 {
			return strings.ReplaceAll(rest[1:1+j], `\"`, `"`)
		}
		return rest[1:]
	}
	if j := strings.IndexByte(rest, ' '); j >= 0 {
		return rest[:j]
	}
	return rest
}
