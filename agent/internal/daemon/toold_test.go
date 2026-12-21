package daemon

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/state"
)

// A 426 agent_too_old on an upload (DESIGN section 56): a status note, an update check at once even though today's check
// ran, no upload retries for a while, and no account-disabled handling.
func TestTooOldChecksForUpdateAtOnceAndRests(t *testing.T) {
	d, e, log, _ := updDaemon(t, true)
	d.Opt.Notify = func(string, string) {}
	runs := 0
	d.Opt.AutoUpdate = func(context.Context) (bool, string, error) { runs++; return false, "up to date", nil }
	d.maybeUpdate(context.Background(), e) // today's check
	if runs != 1 {
		t.Fatalf("runs=%d", runs)
	}
	d.maybeUpdate(context.Background(), e)
	if runs != 1 {
		t.Fatal("a second check on the same day")
	}
	w := &watch{}
	err := &api.APIError{Status: 426, Code: "agent_too_old", MinVersion: "0.11.0"}
	d.fail(w, state.Mapping{LogicalID: "p"}, "push", err)
	if !w.nextTry.After(time.Now()) || w.backoff != 0 {
		t.Fatalf("uploads must rest without backoff growth: %v %v", w.nextTry, w.backoff)
	}
	if !d.disabledUntil.IsZero() {
		t.Fatal("not an account problem")
	}
	n := d.St.QuotaNote(time.Now(), time.Hour)
	if n == nil || n.Quota != "agent_too_old" || n.Message != "This computer must update before it can sync changes." {
		t.Fatalf("note %+v", n)
	}
	d.maybeUpdate(context.Background(), e)
	if runs != 2 {
		t.Fatalf("no immediate update check: runs=%d", runs)
	}
	d.fail(w, state.Mapping{LogicalID: "p"}, "push", err)
	if c := strings.Count(log.String(), "uploads refused"); c != 1 {
		t.Fatalf("log lines %d: %s", c, log)
	}
	d.clearQuota()
	if d.St.QuotaNote(time.Now(), time.Hour) != nil {
		t.Fatal("the note stays after a successful push")
	}
	_ = os.Remove(d.updateStamp())
}
