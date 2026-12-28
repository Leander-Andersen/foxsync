package health

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
)

// Telling the server: listed codes and times only, when they changed, at most every few minutes (docs/PRIVACY.md). An
// older server has no such address and is asked again after an hour.

const (
	sentFile  = "health-sent.json"
	sinceFile = "health-since.json"
	minGap    = 3 * time.Minute
	failGap   = time.Hour
)

type sentNote struct {
	Key    string `json:"key"`
	At     int64  `json:"at"`
	Failed bool   `json:"failed,omitempty"`
}

func loadSince(st *state.State) map[string]int64 {
	m := map[string]int64{}
	_ = json.Unmarshal(st.ReadData(sinceFile), &m)
	return m
}

// wire is one entry per code (the earliest), and remembers since when a code without a time of its own has held.
func wire(st *state.State, rep Report, now time.Time) []api.HealthCode {
	old, since := loadSince(st), map[string]int64{}
	out := []api.HealthCode{}
	at := map[string]int{}
	for _, p := range rep.Problems {
		t := p.Since
		if t == 0 {
			if t = old[p.Code]; t == 0 {
				t = now.UnixMilli()
			}
			since[p.Code] = t
		}
		if i, ok := at[p.Code]; ok {
			out[i].Since = min(out[i].Since, t)
			continue
		}
		at[p.Code] = len(out)
		out = append(out, api.HealthCode{Code: p.Code, Since: t, Why: p.Why})
	}
	if b, err := json.Marshal(since); err == nil && string(b) != string(st.ReadData(sinceFile)) {
		_ = st.WriteData(sinceFile, b)
	}
	return out
}

// Send tells the server what Check found, when that differs from what it was last told.
func Send(ctx context.Context, st *state.State, c *api.Client, version string, rep Report) error {
	cfg, err := st.LoadConfig()
	if err != nil || cfg.DeviceID == "" {
		return err
	}
	now := time.Now()
	codes := wire(st, rep, now)
	var key strings.Builder
	fmt.Fprintf(&key, "%s|%s|%s", cfg.Server, cfg.DeviceID, version)
	for _, x := range codes {
		fmt.Fprintf(&key, "|%s:%d:%s", x.Code, x.Since, x.Why)
	}
	var last sentNote
	_ = json.Unmarshal(st.ReadData(sentFile), &last)
	gap := testknob.Millis("FOXSYNC_TEST_HEALTH_MS", minGap)
	if last.Failed {
		gap = testknob.Millis("FOXSYNC_TEST_HEALTH_MS", failGap)
	} else if last.Key == key.String() {
		return nil
	}
	if now.Sub(time.UnixMilli(last.At)) < gap {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err = c.ReportHealth(cctx, codes)
	b, _ := json.Marshal(sentNote{Key: key.String(), At: now.UnixMilli(), Failed: err != nil})
	_ = st.WriteData(sentFile, b)
	if api.IsStatus(err, 404) {
		return nil // an older server
	}
	return err
}

// Tell is Send for the programs beside the background sync (tray, local page): they speak up when it does not run, or a
// stopped background sync would never be heard of.
func Tell(ctx context.Context, st *state.State, version string, rep Report) {
	cfg, err := st.LoadConfig()
	if err != nil || cfg.Server == "" || cfg.DeviceID == "" || st.UserPaused() || st.Rejected() {
		return
	}
	stopped := false
	for _, p := range rep.Problems {
		stopped = stopped || p.Code == SyncStopped
	}
	if !stopped {
		return
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return
	}
	_ = Send(ctx, st, api.New(base, st.RefreshStore()), version, rep)
}
