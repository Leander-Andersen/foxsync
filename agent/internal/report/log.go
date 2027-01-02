package report

import (
	"bufio"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// The keys of a line of the background sync's log that go into a report; any other key stays on the computer.
var logKeys = map[string]bool{"ts": true, "level": true, "msg": true, "profile": true, "linked_as": true, "family": true, "err": true,
	"version": true, "layer": true, "layers": true, "intent": true, "source": true, "result": true, "files": true, "tick": true, "after": true,
	"paused": true, "waits": true, "keys": true, "running": true, "profiles": true, "unlinked": true, "opened_by": true, "requested_at": true,
	"push_every": true, "poll_every": true, "push_source": true, "poll_source": true, "push_every_min": true, "poll_every_min": true}

// logWindow is the lines of the log between two moments, each rebuilt from its listed keys, their values cleaned. A line
// that is not of the log's shape (the output of a crash) is left out.
func logWindow(path string, from, to time.Time, cl Cleaner) []string {
	out := []string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > 2<<20 {
		_, _ = f.Seek(-2<<20, io.SeekEnd)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if line, at, ok := cleanLine(sc.Text(), cl); ok && !at.Before(from) && !at.After(to) {
			out = append(out, line)
		}
	}
	return out
}

func cleanLine(s string, cl Cleaner) (string, time.Time, bool) {
	var at time.Time
	var parts []string
	for {
		s = strings.TrimLeft(s, " ")
		k, rest, found := strings.Cut(s, "=")
		if !found {
			break
		}
		var v string
		quoted := false
		if q, err := strconv.QuotedPrefix(rest); err == nil {
			v, _ = strconv.Unquote(q)
			rest, quoted = rest[len(q):], true
		} else {
			v, rest, _ = strings.Cut(rest, " ")
		}
		s = rest
		if !logKeys[k] {
			continue
		}
		if k == "ts" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return "", at, false
			}
			at = t
			parts = append(parts, "ts="+v)
			continue
		}
		v = cl.Message(v)
		if quoted || strings.ContainsAny(v, " \"") {
			v = strconv.Quote(v)
		}
		parts = append(parts, k+"="+v)
	}
	if at.IsZero() {
		return "", at, false
	}
	return strings.Join(parts, " "), at, true
}
