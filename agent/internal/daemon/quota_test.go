package daemon

import (
	"strings"
	"testing"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/state"
)

func TestQuotaRefusalHoldsWorkAndLeavesANote(t *testing.T) {
	d, _, log, _ := updDaemon(t, true)
	w := &watch{}
	ae := &api.APIError{Status: 429, Code: "quota_exceeded", Quota: "storage_bytes", Limit: 20 << 30, Used: 21367453491}
	d.fail(w, state.Mapping{LogicalID: "p"}, "push", ae)
	if !d.quotaUntil.After(time.Now().Add(10*time.Minute)) || !w.nextTry.Equal(d.quotaUntil) {
		t.Fatalf("no long hold after a quota refusal: until=%v next=%v", d.quotaUntil, w.nextTry)
	}
	if w.backoff != 0 {
		t.Fatal("a quota refusal is not an ordinary failure with its own doubling backoff")
	}
	n := d.St.QuotaNote(time.Now(), time.Hour)
	if n == nil || !strings.HasPrefix(n.Message, "Storage quota reached: 19.9 GB of 20 GB.") {
		t.Fatalf("note: %+v", n)
	}
	if strings.Count(log.String(), "Storage quota reached") != 1 {
		t.Fatalf("one log line expected: %s", log)
	}
	d.fail(w, state.Mapping{LogicalID: "p"}, "push", ae) // the same refusal again: no second log line
	if strings.Count(log.String(), "Storage quota reached") != 1 {
		t.Fatalf("logged twice: %s", log)
	}
	d.clearQuota(state.Mapping{LogicalID: "p"}, nil)
	if d.St.QuotaNote(time.Now(), time.Hour) != nil || !d.quotaUntil.IsZero() {
		t.Fatal("a successful sync must clear the note")
	}
}

func TestQuotaWait(t *testing.T) {
	if got := quotaWait(&api.APIError{Quota: "commits_per_day", RetryAfter: 7200}); got != 7205*time.Second {
		t.Errorf("commits: %v", got)
	}
	if got := quotaWait(&api.APIError{Quota: "commits_per_day", RetryAfter: 10_000_000}); got > 25*time.Hour {
		t.Errorf("a silly retry_after must be capped: %v", got)
	}
	if got := quotaWait(&api.APIError{Quota: "storage_bytes"}); got != 15*time.Minute {
		t.Errorf("storage: %v", got)
	}
}
