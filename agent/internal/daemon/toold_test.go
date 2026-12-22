package daemon

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/engine"
	"foxsync/internal/state"
)

// A 426 agent_too_old on an upload (DESIGN section 58): a status note, an update check at once even though today's check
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
	// a push with nothing to upload (another profile, or no change) proves nothing: the note and the rest stay, and the
	// next refusal is not announced again
	d.clearQuota(state.Mapping{LogicalID: "p"}, []engine.LayerResult{{Status: engine.StUnchanged}})
	if d.St.QuotaNote(time.Now(), time.Hour) == nil || d.tooOldUntil.IsZero() {
		t.Fatal("an empty push cleared the too-old state")
	}
	d.fail(w, state.Mapping{LogicalID: "p"}, "push", err)
	if c := strings.Count(log.String(), "uploads refused"); c != 1 {
		t.Fatalf("announced again after an empty push: %d", c)
	}
	d.clearQuota(state.Mapping{LogicalID: "p"}, []engine.LayerResult{{Status: engine.StUnchanged}, {Status: engine.StPushed}})
	if d.St.QuotaNote(time.Now(), time.Hour) != nil || !d.tooOldUntil.IsZero() {
		t.Fatal("the note stays after a successful commit")
	}
	_ = os.Remove(d.updateStamp())
}

// After an update the "update needed" note of the old version is not shown any more, whatever its age.
func TestTooOldNoteOfAnotherVersionIsIgnored(t *testing.T) {
	d, _, _, _ := updDaemon(t, true)
	d.Opt.Notify = func(string, string) {}
	d.Opt.Version = "0.10.9"
	d.setTooOld(&api.APIError{Status: 426, Code: "agent_too_old", MinVersion: "0.11.0"})
	defer func() { state.RunningVersion = "" }()
	state.RunningVersion = "0.10.9"
	if d.St.QuotaNote(time.Now(), time.Hour) == nil {
		t.Fatal("the note of the running version must show")
	}
	state.RunningVersion = "0.11.0" // the computer was updated
	if d.St.QuotaNote(time.Now(), time.Hour) != nil {
		t.Fatal("the note of the version that was updated away from is still shown")
	}
}
