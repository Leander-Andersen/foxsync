package engine

import (
	"context"
	"sort"

	"foxsync/internal/api"
)

// CollectBases lists the snapshots this computer holds as the base of a layer, for every linked profile
// (what ReportBases tells the server so retention never prunes them). Sorted, without duplicates (two local
// variants of one profile that share a base count once), at most api.MaxBaseReports entries.
func (e *Engine) CollectBases() []api.BaseReport {
	out := []api.BaseReport{}
	seen := map[api.BaseReport]bool{}
	for _, m := range e.Cfg.Mappings {
		if !api.ValidULID(m.LogicalID) {
			continue
		}
		for _, l := range layersOf(m) {
			sid, err := e.St.Base(m.Key(), l.Name)
			if err != nil || !api.ValidULID(sid) {
				continue
			}
			r := api.BaseReport{ProfileID: m.LogicalID, Layer: l.Name, SnapshotID: sid}
			if !seen[r] {
				seen[r] = true
				out = append(out, r)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.ProfileID != b.ProfileID {
			return a.ProfileID < b.ProfileID
		}
		if a.Layer != b.Layer {
			return a.Layer < b.Layer
		}
		return a.SnapshotID < b.SnapshotID
	})
	if len(out) > api.MaxBaseReports {
		out = out[:api.MaxBaseReports]
	}
	return out
}

// ReportBases sends the current bases to the server.
func (e *Engine) ReportBases(ctx context.Context, b []api.BaseReport) error {
	return e.API.PutBases(ctx, b)
}
