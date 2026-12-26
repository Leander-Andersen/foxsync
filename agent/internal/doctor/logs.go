package doctor

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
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
	version                     string
}

// Warnings that only say a profile legitimately waits, or how it was set up: no problem to report.
var waitingMsgs = []string{"profile was never synced and waits for the browser to close",
	"profile was linked without a recorded choice for the first transfer"}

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
	family := kv["family"]
	if family == "" {
		family = kv["linked_as"]
	}
	return logLine{at: at, level: kv["level"], msg: kv["msg"], profile: kv["profile"], family: family, version: kv["version"]}, true
}

// isProblem: a warning or error of the last 24 hours.
func isProblem(l logLine, now time.Time) bool {
	return (l.level == "warn" || l.level == "error") && !isWaiting(l.msg) && l.at.After(now.Add(-24*time.Hour))
}

// lastProblem says what the background sync last complained about for this profile copy ("" = nothing lately), to
// explain a state that is not fine. A line that names no browser counts for each.
func lastProblem(lines []logLine, m state.Mapping, now time.Time) string {
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		if l.profile == m.LogicalID && (l.family == "" || l.family == m.Family) && isProblem(l, now) {
			return " The last problem the background sync logged for it, " + ago(now.Sub(l.at)) + " ago: \"" + shortMsg(l.msg) + "\"."
		}
	}
	return ""
}

func shortMsg(s string) string {
	s = textsafe.Clean(s)
	if len(s) > 100 {
		s = textsafe.Cut(s, 100) + "..."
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
