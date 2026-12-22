package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"foxsync/internal/engine"
	"foxsync/internal/state"
)

// A note an earlier run left behind is removed by the first committed push of this one.
func TestALeftoverRefusalNoteGoesWithTheFirstCommit(t *testing.T) {
	d, _, _, _ := updDaemon(t, true)
	note := func() bool { n, _ := d.St.RawQuotaNote(); return n != nil }
	for _, q := range []string{"storage_bytes", "agent_too_old"} {
		d = New(d.St, d.Opt)
		if err := d.St.SaveQuotaNote(&state.QuotaNote{Quota: q, At: time.Now().UnixMilli()}); err != nil {
			t.Fatal(err)
		}
		d.clearQuota(state.Mapping{LogicalID: "p"}, nil)
		if !note() {
			t.Fatal(q + ": a round with nothing to upload proves nothing")
		}
		d.clearQuota(state.Mapping{LogicalID: "p"}, []engine.LayerResult{{Status: engine.StPushed}})
		if note() {
			t.Fatal(q + ": the leftover note stays")
		}
	}
}

// After the computer slept, the wall clock has moved much further than the loop waited.
func TestAPauseIsLogged(t *testing.T) {
	d, _, log, _ := updDaemon(t, true)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_RETRY_MS", "1") // the wait of a computer that is not enrolled
	d = New(d.St, Options{Log: log, Tick: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	d.wallNow = func() int64 {
		calls++
		if calls == 6 {
			cancel()
		}
		// two looks per wait: only the first wait spans two hours
		if calls >= 2 {
			return int64(2 * time.Hour)
		}
		return 0
	}
	if err := d.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if c := strings.Count(log.String(), `msg="resumed after a pause" after="2h0m0s"`); c != 1 {
		t.Fatalf("%d lines:\n%s", c, log)
	}
}
