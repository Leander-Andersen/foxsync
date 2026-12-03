package tray

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestField(t *testing.T) {
	l := `ts=2026-12-02T10:00:00Z level=warn msg="push failed" profile="01ABC" err="a \"quoted\" word"`
	for k, want := range map[string]string{"ts": "2026-12-02T10:00:00Z", "level": "warn", "msg": "push failed", "profile": "01ABC", "err": `a "quoted" word`, "nope": ""} {
		if got := field(l, k); got != want {
			t.Errorf("field(%q) = %q, want %q", k, got, want)
		}
	}
}

func TestRecentProblem(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	line := func(ago time.Duration, level, msg string) string {
		return `ts=` + now.Add(-ago).Format(time.RFC3339) + ` level=` + level + ` msg="` + msg + `"`
	}
	cases := []struct {
		name  string
		lines []string
		want  bool
	}{
		{"empty", nil, false},
		{"info only", []string{line(time.Minute, "info", "engine ready")}, false},
		{"fresh error", []string{line(2*time.Minute, "error", "account disabled")}, true},
		{"fresh failure warning", []string{line(time.Minute, "warn", "push failed")}, true},
		{"harmless warning", []string{line(time.Minute, "warn", "linked profile was last opened by the other browser")}, false},
		{"old error", []string{line(time.Hour, "error", "x"), line(time.Minute, "info", "ok")}, false},
	}
	for _, c := range cases {
		if got := recentProblem(c.lines, now); got != c.want {
			t.Errorf("%s: got %v want %v (%s)", c.name, got, c.want, strings.Join(c.lines, " | "))
		}
	}
}

func TestReport(t *testing.T) {
	now := time.Date(2026, 12, 3, 23, 41, 0, 0, time.UTC)
	ti, b := Report("== x\n  uploaded: nothing changed\nsummary: 1 profile(s) synced at 23:41:00: 0 uploaded, 0 downloaded, 1 unchanged, 0 with deferred files, 0 problem(s)\n", "", nil, now)
	if ti != "foxsync: synced 23:41" || !strings.Contains(b, "1 profile(s) synced") {
		t.Errorf("success: %q %q", ti, b)
	}
	ti, b = Report("", "error: layer common: boom\nfoxsync: \n", errors.New("exit status 1"), now)
	if ti != "foxsync: sync did not finish" || b != "foxsync:" {
		t.Errorf("failure: %q %q", ti, b)
	}
}
