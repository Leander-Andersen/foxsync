package engine

import (
	"strings"
	"testing"

	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

func TestSummaryStatesBothDirections(t *testing.T) {
	t.Parallel()
	m := state.Mapping{Family: "waterfox"}
	un := []LayerResult{{Layer: "common", Status: StUnchanged}, {Layer: "waterfox", Status: StUnchanged}}
	if s := (SyncOutcome{Mapping: m, Pushed: un}).Summary(); s.Uploaded != "nothing changed" || s.Downloaded != "nothing new" || s.Kind != "nothing" {
		t.Errorf("idle: %+v", s)
	}
	up := []LayerResult{{Layer: "common", Status: StPushed}, {Layer: "waterfox", Status: StUnchanged}}
	if s := (SyncOutcome{Mapping: m, Pushed: up}).Summary(); s.Uploaded != "common" || s.Downloaded != "nothing new" || s.Kind != "uploaded" {
		t.Errorf("upload: %+v", s)
	}
	behind := []LayerResult{{Layer: "common", Status: StBehind}}
	applied := &RestoreResult{Backup: "/x/b-1.tar.gz", Applied: map[string]string{"common": "x"}, Apply: &snapshot.ApplyResult{Written: 3}}
	s := (SyncOutcome{Mapping: m, Pushed: behind, Pulled: []PullResult{{Layer: "common"}}, Applied: applied}).Summary()
	if !strings.HasPrefix(s.Downloaded, "3 change(s), applied (backup b-1.tar.gz)") || s.Kind != "downloaded" || s.Uploaded != "nothing changed" {
		t.Errorf("applied: %+v", s)
	}
	s = (SyncOutcome{Mapping: m, Pushed: behind, Pulled: []PullResult{{Layer: "common"}}}).Summary()
	if s.Downloaded != "will apply when Waterfox closes" {
		t.Errorf("in use: %+v", s)
	}
	if s := (SyncOutcome{Mapping: m, Conflict: &ConflictError{}}).Summary(); s.Kind != "conflict" || !strings.Contains(s.Uploaded, "not uploaded") {
		t.Errorf("conflict: %+v", s)
	}
	d := []LayerResult{{Layer: "common", Status: StUnchanged, Deferred: []string{"content-prefs.sqlite"}}}
	if s := (SyncOutcome{Mapping: m, Pushed: d}).Summary(); !strings.Contains(s.Uploaded, "1 file(s) deferred") || s.Kind != "deferred" {
		t.Errorf("deferred: %+v", s)
	}
}
