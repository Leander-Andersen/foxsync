package engine

import (
	"context"
	"path/filepath"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/state"
)

// localName is the name a profile has in its browser's profiles.ini (falls back to the directory name).
func (e *Engine) localName(m state.Mapping) string {
	if ps, err := e.LocalProfiles(); err == nil {
		for _, p := range ps {
			if p.Path == m.Path && p.Name != "" {
				return p.Name
			}
		}
	}
	return filepath.Base(m.Path)
}

// ConflictCount is the number of unresolved conflict entries in the remote head manifests of the
// layers a mapping uses (0 when they cannot be read).
func (e *Engine) conflictCount(ctx context.Context, m state.Mapping, heads map[string]string) int {
	e, kerr := e.scoped(ctx, m.LogicalID)
	if kerr != nil {
		return 0
	}
	n := 0
	for _, l := range layersOf(m) {
		head := heads[l.Name]
		if head == "" {
			continue
		}
		if c, ok := e.conflictsOf(ctx, m.LogicalID, l.Name, head); ok { // remembered per head id: no manifest download while nothing moved
			n += c
		}
	}
	return n
}

// BuildVariantReports describes every linked local profile for the server (no content, no paths).
func (e *Engine) BuildVariantReports(ctx context.Context) []api.VariantReport {
	guards, _ := e.St.Guard()
	out := []api.VariantReport{}
	seen := map[string]bool{}
	for _, m := range e.Cfg.Mappings {
		if !api.ValidULID(m.LogicalID) || !dirExists(m.Path) {
			continue
		}
		name := e.localName(m)
		k := m.LogicalID + "|" + m.Family + "|" + name
		if seen[k] { // two profiles with the same name: the server keys on the name
			name += " (" + filepath.Base(m.Path) + ")"
			k = m.LogicalID + "|" + m.Family + "|" + name
			if seen[k] {
				continue
			}
		}
		seen[k] = true
		r := api.VariantReport{ProfileID: m.LogicalID, Family: m.Family, LocalName: name}
		r.InUse, _ = discover.InUse(m.Path)
		if t := e.St.Time("push", m.Key()); t > 0 {
			r.LastPushAt = &t
		}
		if t := e.St.Time("apply", m.Key()); t > 0 {
			r.LastApplyAt = &t
		}
		heads := map[string]string{}
		for _, l := range layersOf(m) {
			head, err := e.HeadCached(ctx, m.LogicalID, l.Name, HeadMaxAge)
			if err != nil {
				continue
			}
			heads[l.Name] = head
			base, _ := e.St.Base(m.Key(), l.Name)
			if e.Waits(ctx, m, l.Name, base, head) {
				r.PendingRemote = true
			}
		}
		// A copy that was already like the others uploads and applies nothing, ever; a round that went through is what
		// says it has caught up (else the server would show it as never synced).
		if r.LastPushAt == nil && r.LastApplyAt == nil && !r.PendingRemote && len(heads) > 0 {
			if t := e.St.Time("sync", m.Key()); t > 0 {
				r.LastApplyAt = &t
			}
		}
		r.Conflicts = e.conflictCount(ctx, m, heads)
		_ = e.St.UpdateCopyHealth(m.Key(), func(c *state.CopyHealth) { c.Conflicts = r.Conflicts }) // for the health check
		if g, ok := guards[m.Path]; ok {
			r.Guard = &api.GuardState{Flagged: true, OpenedBy: g.Seen, Restored: g.Restored}
		}
		out = append(out, r)
	}
	return out
}

// ReportVariants sends the variant report to the server. It is best effort: a failure is returned
// for logging but must never break a sync.
func (e *Engine) ReportVariants(ctx context.Context) error {
	if err := e.API.PutVariants(ctx, e.BuildVariantReports(ctx)); err != nil {
		return err
	}
	if t := e.St.Time("sync", "device"); t > 0 {
		_ = e.API.PostSynced(ctx, t) // the server's per-device "last synced"; best effort
	}
	return nil
}
