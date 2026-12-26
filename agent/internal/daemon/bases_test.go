package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"foxsync/internal/api"
)

func TestBasesReporterSchedule(t *testing.T) {
	var sent [][]api.BaseReport
	put := func(_ context.Context, b []api.BaseReport) error { sent = append(sent, b); return nil }
	cur := []api.BaseReport{}
	collect := func() []api.BaseReport { return cur }
	var r basesReporter
	t0 := time.Now()
	ctx := context.Background()
	step := func(d time.Duration) {
		if err := r.maybe(ctx, t0.Add(d), collect, put); err != nil {
			t.Fatal(err)
		}
	}

	step(0) // nothing to report yet
	if len(sent) != 0 {
		t.Fatal("reported an empty set before anything was held")
	}
	cur = []api.BaseReport{{ProfileID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", Layer: "common", SnapshotID: "01HZZZZZZZZZZZZZZZZZZZZZZ1"}}
	step(time.Minute)
	step(2 * time.Minute) // unchanged: quiet
	if len(sent) != 1 {
		t.Fatalf("want 1 report, got %d", len(sent))
	}
	cur = []api.BaseReport{{ProfileID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", Layer: "common", SnapshotID: "01HZZZZZZZZZZZZZZZZZZZZZZ2"}}
	step(3 * time.Minute) // changed
	if len(sent) != 2 {
		t.Fatalf("want 2 reports, got %d", len(sent))
	}
	step(30 * time.Minute)
	if len(sent) != 2 {
		t.Fatal("reported again without a change inside the hour")
	}
	step(70 * time.Minute) // the hourly refresh
	if len(sent) != 3 {
		t.Fatalf("want hourly refresh, got %d reports", len(sent))
	}
	cur = []api.BaseReport{} // everything unlinked: the empty set is reported once
	step(71 * time.Minute)
	if len(sent) != 4 || len(sent[3]) != 0 {
		t.Fatalf("empty set not reported: %v", sent)
	}
}

func TestBasesReporterFailureAndOldServer(t *testing.T) {
	ctx := context.Background()
	cur := []api.BaseReport{{ProfileID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", Layer: "common", SnapshotID: "01HZZZZZZZZZZZZZZZZZZZZZZ1"}}
	collect := func() []api.BaseReport { return cur }
	t0 := time.Now()

	// a failure is returned once, then retried only after a pause
	var r basesReporter
	calls := 0
	boom := func(context.Context, []api.BaseReport) error { calls++; return errors.New("boom") }
	if err := r.maybe(ctx, t0, collect, boom); err == nil {
		t.Fatal("failure not returned")
	}
	if err := r.maybe(ctx, t0.Add(time.Minute), collect, boom); err != nil || calls != 1 {
		t.Fatalf("retried too soon: err=%v calls=%d", err, calls)
	}
	if err := r.maybe(ctx, t0.Add(6*time.Minute), collect, boom); err == nil || calls != 2 {
		t.Fatalf("not retried after the pause: err=%v calls=%d", err, calls)
	}

	// an older server (404): no error, remembered, asked again only after a day
	srvCalls := 0
	oldServer := func(context.Context, []api.BaseReport) error {
		srvCalls++
		return &api.APIError{Status: 404, Code: "not_found"}
	}
	var old basesReporter
	for i := 0; i < 5; i++ {
		if err := old.maybe(ctx, t0.Add(time.Duration(i)*10*time.Minute), collect, oldServer); err != nil {
			t.Fatalf("old server must not be an error: %v", err)
		}
	}
	if srvCalls != 1 {
		t.Fatalf("old server asked %d times", srvCalls)
	}
	_ = old.maybe(ctx, t0.Add(25*time.Hour), collect, oldServer)
	if srvCalls != 2 {
		t.Fatalf("not asked again after a day: %d", srvCalls)
	}
}
