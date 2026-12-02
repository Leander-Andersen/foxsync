// TEMPORARY developer diagnostics — remove before the repo goes public.

package diag

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestScrub(t *testing.T) {
	Reset()
	AddHomes("/home/alice")
	cases := []struct{ in, want string }{
		{"open /home/alice/.mozilla/firefox/x.default/prefs.js: no such file", "open ~/.mozilla/firefox/x.default/prefs.js: no such file"},
		{"lstat /tmp/scratch/e2e/machA/file: denied", "lstat <path>: denied"},
		{`Get "https://foxsync.example.org/api/me?x=1": EOF`, `Get "<url>": EOF`},
		{"mail bob@example.com failed", "mail <email> failed"},
		{"token fsa_" + strings.Repeat("A", 43) + " bad", "token <token> bad"},
		{`C:\Users\bob\AppData\x broke`, "<path> broke"},
		{"read and/or write", "read and/or write"},
		{"(/var/lib/x/y)", "(<path>)"},
	}
	for _, c := range cases {
		if got := Scrub(c.in); got != c.want {
			t.Errorf("Scrub(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := Scrub(strings.Repeat("x", 1000)); len(got) != maxStr {
		t.Errorf("not capped: %d", len(got))
	}
}

func TestRelFile(t *testing.T) {
	Reset()
	for in, want := range map[string]string{
		"places.sqlite": "places.sqlite",
		"storage/default/https+++example.com/ls/data.sqlite": "storage/default/<origin>/ls/data.sqlite",
		"/home/alice/.mozilla/x/places.sqlite":               "",
		"../etc/passwd":                                      "",
		"~/x":                                                "",
		`C:\x\y`:                                             "",
	} {
		if got := RelFile(in); got != want {
			t.Errorf("RelFile(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRecordedEventsAreScrubbed(t *testing.T) {
	Reset()
	AddHomes("/home/alice")
	Error("push_failed", errors.New("open /home/alice/.mozilla/p/prefs.js: boom"), map[string]any{"url": "https://x.org/a", "n": 3, "obj": struct{}{}})
	Warn("deferred", "/home/alice/abs.sqlite", nil)
	var sent []byte
	SetSender(func(_ context.Context, b []byte) (int, error) { sent = b; return 204, nil })
	Flush(context.Background())
	if Pending() != 0 {
		t.Fatalf("pending %d", Pending())
	}
	s := string(sent)
	for _, bad := range []string{"/home/alice", "https://", "abs.sqlite"} {
		if strings.Contains(s, bad) {
			t.Errorf("payload leaks %q: %s", bad, s)
		}
	}
	if !strings.Contains(s, `~/.mozilla/p/prefs.js`) || strings.Contains(s, "obj") {
		t.Errorf("unexpected payload %s", s)
	}
}

func TestQueueDropsOldest(t *testing.T) {
	Reset()
	for i := 0; i < QueueMax+25; i++ {
		Info("e", map[string]any{"i": i})
	}
	if Pending() != QueueMax {
		t.Fatalf("pending %d", Pending())
	}
	if def.queue[0].Data["i"] != 25 {
		t.Fatalf("oldest not dropped: %v", def.queue[0].Data)
	}
}

func TestFlushBatchesRetriesAndDisables(t *testing.T) {
	Reset()
	for i := 0; i < 120; i++ {
		Timing("t", time.Millisecond, nil)
	}
	var sizes []int
	status := 200
	SetSender(func(_ context.Context, b []byte) (int, error) {
		var p struct{ Events []json.RawMessage }
		_ = json.Unmarshal(b, &p)
		sizes = append(sizes, len(p.Events))
		return status, nil
	})
	status = 503
	Flush(context.Background())
	if Pending() != 120 {
		t.Fatalf("events lost on 503: %d", Pending())
	}
	status = 200
	sizes = nil
	Flush(context.Background())
	if len(sizes) != 2 || sizes[0] != BatchMax || Pending() != 20 {
		t.Fatalf("sizes %v pending %d", sizes, Pending())
	}
	status = 404
	Flush(context.Background())
	Info("after", nil)
	if Pending() != 0 {
		t.Fatalf("404 must disable sending and drop events, pending %d", Pending())
	}
}
