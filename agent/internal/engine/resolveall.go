package engine

import (
	"context"
	"errors"
	"slices"

	"foxsync/internal/snapshot"
)

// resolveRounds bounds how often ResolveAll goes over the layers again when another computer keeps committing.
const resolveRounds = 4

type LayerResolved struct {
	Layer string
	ResolveResult
}

type ResolveAllResult struct {
	Layers []LayerResolved // one per commit
	Left   []ConflictView  // picked, but still listed
	// Changed: still listed, but the value in use (or, for a storage unit, of one of its parts) is not the one that was
	// shown; not touched.
	Changed   []ConflictView
	Elsewhere int            // picked, and resolved by somebody else meanwhile
	New       []ConflictView // appeared while resolving and needs the owner; never picked, so not touched
}

// ResolveAll resolves picks (conflict id -> action) over every layer they are in. seen is the list the picks were made
// from. Resolving a layer first pushes this computer's closed copies, which moves the heads of the other layers (and
// another computer may commit at any time), so each layer is read again right before it is resolved. An entry's id
// covers the losing value, so an entry with the same id is the same conflict. The error is the first one that was not
// just a moved head; the result is valid with it.
func (e *Engine) ResolveAll(ctx context.Context, lid string, seen []ConflictView, picks map[string]string) (*ResolveAllResult, error) {
	res := &ResolveAllResult{}
	var layers []string
	known, failed := map[string]bool{}, map[string]bool{}
	shown, done := map[string]string{}, map[string]bool{}
	for _, c := range seen {
		known[c.ID], shown[c.ID] = true, c.CurrentHash
		if picks[c.ID] != "" && !slices.Contains(layers, c.Layer) {
			layers = append(layers, c.Layer)
		}
	}
	slices.SortStableFunc(layers, func(a, b string) int {
		return slices.Index(e.allLayers(), a) - slices.Index(e.allLayers(), b)
	})
	var firstErr error
	for round := 0; round < resolveRounds; round++ {
		tried := false
		for _, layer := range layers {
			if failed[layer] {
				continue
			}
			list, err := e.Conflicts(ctx, lid)
			if err != nil {
				return res, errors.Join(firstErr, err)
			}
			now := map[string]string{}
			head := ""
			stay := movedViews(list, picks, shown)
			for _, c := range list {
				if c.Layer == layer && picks[c.ID] != "" && !stay[c.ID] {
					now[c.ID], head = picks[c.ID], c.Snapshot
				}
			}
			if len(now) == 0 {
				continue
			}
			tried = true
			r, err := e.resolveConflicts(ctx, lid, layer, head, now, shown)
			if r != nil {
				for _, id := range r.ids {
					done[id] = true
				}
				res.Layers = append(res.Layers, LayerResolved{layer, *r})
			}
			var stale *StaleError
			if err != nil && !errors.As(err, &stale) {
				failed[layer] = true // the same again would fail the same way; the other layers are still done
				if firstErr == nil {
					firstErr = err
				}
			}
		}
		if !tried {
			break
		}
	}
	list, err := e.Conflicts(ctx, lid)
	if err != nil {
		return res, errors.Join(firstErr, err)
	}
	listed := map[string]bool{}
	stay := movedViews(list, picks, shown)
	for _, c := range list {
		listed[c.ID] = true
		switch {
		case picks[c.ID] != "" && stay[c.ID]:
			res.Changed = append(res.Changed, c)
		case picks[c.ID] != "":
			res.Left = append(res.Left, c)
		case !known[c.ID] && !c.Auto:
			res.New = append(res.New, c)
		}
	}
	for id := range picks {
		if !listed[id] && !done[id] {
			res.Elsewhere++
		}
	}
	return res, firstErr
}

// movedViews lists the picked entries that are left as they are: the value in use is not the one shown, or the entry
// is part of a storage unit of which that is so (DESIGN section 76).
func movedViews(list []ConflictView, picks, shown map[string]string) map[string]bool {
	out := map[string]bool{}
	type group struct {
		layer, id, unit string
		at              int64
	}
	unit := func(c ConflictView) group {
		id, u := unitOf(snapshot.ConflictEntry{Kind: c.Kind, Key: c.Key})
		return group{c.Layer, id, u, c.At}
	}
	bad := map[group]bool{}
	for _, c := range list {
		if picks[c.ID] != "" && c.CurrentHash != shown[c.ID] {
			out[c.ID] = true
			bad[unit(c)] = true
		}
	}
	for _, c := range list {
		if g := unit(c); picks[c.ID] != "" && g.unit != "" && bad[g] {
			out[c.ID] = true
		}
	}
	return out
}
