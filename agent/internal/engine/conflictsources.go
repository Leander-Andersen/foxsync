package engine

import (
	"bytes"
	"context"
	"encoding/json"

	"foxsync/internal/api"
	"foxsync/internal/snapshot"
)

// Which computer a side of a conflict is from, for the Conflicts page. A conflict entry does not say; the history does:
// a value is from the computer that saved the oldest version of the unbroken row holding it. Where that cannot be told
// (too far back, removed by retention) nothing is claimed.

const sourceSteps = 30

// Source is who saved a side and when (server time, ms). Zero = unknown.
type Source struct {
	By   string `json:"by,omitempty"`
	When int64  `json:"when,omitempty"`
}

// ConflictSources fills in CurrentFrom and OtherFrom of the listed conflicts of one profile. Best effort.
func (e *Engine) ConflictSources(ctx context.Context, lid string, views []ConflictView) {
	e, kerr := e.scoped(ctx, lid)
	if kerr != nil {
		return
	}
	layers := map[string][]int{}
	for i, v := range views {
		layers[v.Layer] = append(layers[v.Layer], i)
	}
	for layer, list := range layers {
		page, err := e.API.SnapshotsPage(ctx, lid, layer, "", 100)
		if err != nil || page.Head == nil {
			continue
		}
		h := &history{ctx: ctx, e: e, lid: lid, layer: layer, by: map[string]*api.Snapshot{}, man: map[string]*snapshot.Manifest{}}
		for i := range page.Snapshots {
			h.by[page.Snapshots[i].ID] = &page.Snapshots[i]
		}
		head := h.load(*page.Head)
		if head == nil {
			continue
		}
		for _, i := range list {
			for _, c := range head.Conflicts {
				if conflictID(layer, c) == views[i].ID {
					views[i].CurrentFrom, views[i].OtherFrom = h.sources(*page.Head, c)
					break
				}
			}
		}
	}
}

type history struct {
	ctx        context.Context
	e          *Engine
	lid, layer string
	by         map[string]*api.Snapshot
	man        map[string]*snapshot.Manifest
}

func (h *history) load(sid string) *snapshot.Manifest {
	if m, ok := h.man[sid]; ok {
		return m
	}
	_, _, m, err := h.e.LoadManifest(h.ctx, h.lid, h.layer, sid)
	if err != nil {
		m = nil
	}
	h.man[sid] = m
	return m
}

// oldest is the oldest version of the unbroken row from sid back for which holds is true, and whether that is known to
// be where the row begins.
func (h *history) oldest(sid string, holds func(*snapshot.Manifest) bool) (first *api.Snapshot, known bool) {
	for range sourceSteps {
		s := h.by[sid]
		if s == nil {
			return first, false
		}
		m := h.load(sid)
		if m == nil {
			return first, false
		}
		if !holds(m) {
			return first, true
		}
		first = s
		if s.ParentID == nil {
			return first, true
		}
		sid = *s.ParentID
	}
	return first, false
}

func (h *history) sources(head string, c snapshot.ConflictEntry) (current, other Source) {
	same := func(want json.RawMessage) func(*snapshot.Manifest) bool {
		return func(m *snapshot.Manifest) bool {
			v, ok := currentValue(m, c)
			return ok && bytes.Equal(canonicalJSON(v), canonicalJSON(want))
		}
	}
	from := func(sid string, holds func(*snapshot.Manifest) bool) Source {
		if s, known := h.oldest(sid, holds); known && s != nil {
			return Source{By: s.DeviceName, When: s.CreatedAt}
		}
		return Source{}
	}
	if now, ok := currentValue(h.man[head], c); ok {
		current = from(head, same(now))
	}
	// the merge that recorded the entry
	id := conflictID(h.layer, c)
	merged, known := h.oldest(head, func(m *snapshot.Manifest) bool {
		for _, x := range m.Conflicts {
			if conflictID(h.layer, x) == id {
				return true
			}
		}
		return false
	})
	if !known || merged == nil {
		return current, other
	}
	switch {
	case c.Kept == "remote": // the value of the computer that merged lost
		other = Source{By: merged.DeviceName, When: merged.CreatedAt}
	case c.Kept == "local" && merged.ParentID != nil && len(c.Other) > 0:
		other = from(*merged.ParentID, same(c.Other))
	}
	return current, other
}

func canonicalJSON(b []byte) []byte {
	var v any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return b
	}
	out, err := json.Marshal(v)
	if err != nil {
		return b
	}
	return out
}
