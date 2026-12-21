package doctor

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"foxsync/internal/discover"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

// The background sync's log (key=value lines without profile contents) is how doctor judges one profile apart from the
// others: the last sync time is one time for the whole computer and moves after any profile's good round.

type logLine struct {
	at                          time.Time
	level, msg, profile, family string
	network                     bool // the error is that of a request that did not get through
}

// Lines that report a round that went through (matched as the start of the message, but "synced" only as a whole).
var successPrefixes = []string{"pushed while running", "applied remote changes", "first transfer finished",
	"synced bookmarks added to the profile", "syncing again after a problem", "first round since the start went through"}

// A request of Go's HTTP client that got no answer reads `Get "https://...": reason`.
var networkErr = regexp.MustCompile(`(Get|Post|Put|Patch|Delete|Head) "https?://`)

// Lines that end particular problems of a profile (or of the computer), whatever else happens.
var recoveries = []struct{ line, problem string }{
	{"encryption key available", "profile skipped: this device does not have its encryption key"},
	{"native files restored", "linked profile was last opened by the other browser"},
	{"native files restored", "could not restore native files"},
	{"cross-browser flag cleared", "linked profile was last opened by the other browser"},
	{"cross-browser flag cleared", "could not restore native files"},
	{"the account is enabled again", "the account of this device is disabled"},
}

const readAgain = "file can be read again and is synced: "

func recovers(s, p logLine) bool {
	if f, ok := strings.CutPrefix(s.msg, readAgain); ok {
		return strings.HasPrefix(p.msg, "skipped "+f+":")
	}
	for _, r := range recoveries {
		if strings.HasPrefix(s.msg, r.line) && strings.HasPrefix(p.msg, r.problem) {
			return true
		}
	}
	return false
}

// goodTimes are the recorded last good rounds of one profile copy (state.NoteGood), in unix milliseconds.
type goodTimes struct{ push, sync, poll int64 }

func goodOf(st *state.State, m state.Mapping) goodTimes {
	return goodTimes{st.Time("goodpush", m.Key()), st.Time("goodsync", m.Key()), st.Time("goodpoll", m.Key())}
}

// covers: a later good round of a kind that does what failed. A poll only proves that asking the server works, an upload
// round says nothing about bringing changes in.
func (g goodTimes) covers(p logLine) bool {
	var t int64
	switch {
	case p.msg == "poll failed" || p.msg == "key lookup failed":
		t = max(g.push, g.sync, g.poll)
	case p.msg == "push failed" || p.msg == "push (conflict) failed":
		t = max(g.push, g.sync)
	case p.msg == "sync failed" || p.msg == "sync (conflict) failed" || p.msg == "first transfer failed" || p.msg == "bookmark apply failed":
		t = g.sync
	default:
		for _, r := range recoveries[:5] {
			if strings.HasPrefix(p.msg, r.problem) {
				t = g.sync
			}
		}
	}
	return t/1000 > p.at.Unix() // the log has whole seconds
}

// lastFinalSync is when the background sync last began the sync that follows closing the browser.
func lastFinalSync(lines []logLine, m state.Mapping) (at time.Time) {
	for _, l := range lines {
		if l.msg == "browser exited; final sync" && l.profile == m.LogicalID && (l.family == "" || l.family == m.Family) && l.at.After(at) {
			at = l.at
		}
	}
	return at
}

// Warnings that only say a profile legitimately waits, or how it was set up: no problem to report.
var waitingMsgs = []string{"profile was never synced and waits for the browser to close",
	"profile was linked without a recorded choice for the first transfer"}

func isSuccess(msg string) bool {
	if msg == "synced" {
		return true
	}
	for _, s := range successPrefixes {
		if strings.HasPrefix(msg, s) {
			return true
		}
	}
	return false
}

func isWaiting(msg string) bool {
	for _, s := range waitingMsgs {
		if strings.HasPrefix(msg, s) {
			return true
		}
	}
	return false
}

// readLog reads the whole log: a cap would let one busy profile push another one's errors out of sight. there is false
// when no log exists; err when one exists and cannot be read.
func readLog(st *state.State) (lines []logLine, there bool, err error) {
	f, err := os.Open(st.DaemonLogPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	defer f.Close()
	rd := bufio.NewReader(f)
	for {
		s, rerr := rd.ReadString('\n')
		if l, ok := parseLogLine(strings.TrimRight(s, "\r\n")); ok {
			lines = append(lines, l)
		}
		if rerr != nil {
			if rerr.Error() == "EOF" {
				return lines, true, nil
			}
			return lines, true, rerr
		}
	}
}

// parseLogLine reads "key=value key="quoted value" ...".
func parseLogLine(s string) (l logLine, ok bool) {
	kv := map[string]string{}
	for {
		s = strings.TrimLeft(s, " ")
		k, rest, found := strings.Cut(s, "=")
		if !found {
			break
		}
		var v string
		if q, err := strconv.QuotedPrefix(rest); err == nil {
			v, _ = strconv.Unquote(q)
			s = rest[len(q):]
		} else {
			v, s, _ = strings.Cut(rest, " ")
		}
		if _, dup := kv[k]; !dup {
			kv[k] = v
		}
	}
	at, err := time.Parse(time.RFC3339, kv["ts"])
	if err != nil {
		return l, false // a torn line
	}
	return logLine{at: at, level: kv["level"], msg: kv["msg"], profile: kv["profile"], family: kv["family"], network: networkErr.MatchString(kv["err"])}, true
}

// problem is one unrecovered warning or error.
type problem struct {
	at  time.Time
	msg string
}

// sameProfile: does the success line s prove that the problem line p of the same synced profile was got over? A problem
// of one browser's copy is not got over by the other browser's success. variants is how many copies are linked here.
func sameProfile(p, s logLine, variants int) bool {
	if p.profile != s.profile {
		return false
	}
	if p.family == "" || p.family == s.family {
		return true
	}
	return s.family == "" && variants <= 1 // an older background sync does not name the browser on its success lines
}

// profileProblems are the warnings and errors of the last 24 hours about one linked profile that no later success line
// of the same profile got over.
func profileProblems(lines []logLine, m state.Mapping, variants int, since time.Time, good goodTimes) []problem {
	var out []problem
	for i, p := range lines {
		if p.profile != m.LogicalID || (p.family != "" && p.family != m.Family) || !p.at.After(since) {
			continue
		}
		if (p.level != "warn" && p.level != "error") || isWaiting(p.msg) {
			continue
		}
		over := good.covers(p)
		for _, s := range lines[i+1:] {
			if (isSuccess(s.msg) || recovers(s, p)) && sameProfile(p, s, variants) {
				over = true
				break
			}
		}
		if !over {
			out = append(out, problem{p.at, shortMsg(p.msg)})
		}
	}
	return out
}

// generalProblems are those that name no linked profile: history after a later good sync of anything.
// A request that did not get through is over once the server was reached again (contact), whoever reached it.
func generalProblems(lines []logLine, mappings []state.Mapping, since, contact time.Time) []problem {
	linked := map[string]bool{}
	for _, m := range mappings {
		linked[m.LogicalID] = true
	}
	var out []problem
	for i, p := range lines {
		if linked[p.profile] || !p.at.After(since) || (p.level != "warn" && p.level != "error") || isWaiting(p.msg) {
			continue
		}
		if p.network && contact.Unix() > p.at.Unix() || slices.ContainsFunc(lines[i+1:], func(s logLine) bool { return s.profile == p.profile && recovers(s, p) }) {
			continue
		}
		out = append(out, problem{p.at, shortMsg(p.msg)})
	}
	return out
}

func shortMsg(s string) string {
	s = textsafe.Clean(s)
	if len(s) > 100 {
		s = s[:100] + "..."
	}
	return s
}

// startGap: a start of the background sync after a silence this long means the computer was off or asleep. A program
// that keeps crashing and starting again leaves no such silence.
const startGap = time.Hour

// awakeSince is the last time the computer is known to have started or woken (zero: not known).
func awakeSince(lines []logLine, boot time.Time) time.Time {
	at := boot
	for i, l := range lines {
		woke := strings.HasPrefix(l.msg, "resumed after a pause") ||
			(l.msg == "daemon started" && i > 0 && l.at.Sub(lines[i-1].at) >= startGap)
		if woke && l.at.After(at) {
			at = l.at
		}
	}
	return at
}

func familyTitle(m state.Mapping) string {
	return nameOf(m) + " (" + discover.BrowserTitle(m.Family) + ")"
}
