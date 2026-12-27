package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/merge"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Making a version current from a device (DESIGN section 43). Devices refuse a layer head whose generation is below one
// they have seen (section 31), so the server cannot simply point a head back at an old snapshot: every computer would
// refuse it as a rollback. Instead a device commits the wanted content as a NEW snapshot on top of the current head,
// stamped with a generation above everything it has seen. Old snapshots stay in the history; nothing is deleted.
//
//   - UseLocal: this computer's copy of the profile becomes the current version of every layer it syncs ("push and
//     overwrite"). Remote changes since this computer's last sync are not merged in; they stay in the history.
//   - MakeCurrent: an existing snapshot of one layer becomes the current version again. Every computer applies it on its
//     next sync (its own local changes are merged on top as usual).

// MakeCurrentResult is one layer that was committed.
type MakeCurrentResult struct {
	Layer      string `json:"layer"`
	Snapshot   string `json:"snapshot"`    // the new head
	Replaced   string `json:"replaced"`    // the head it was committed on ("" = the layer was empty)
	FromSource string `json:"from_source"` // the snapshot whose content was copied (MakeCurrent) or "local"
}

// commitOver commits a stamped manifest on top of the current head of (lid, layer), retrying once if another device
// committed in between. The head's manifest is read for its conflict lists (prepare gets it, nil when it is damaged or
// is the very snapshot this device refuses). prepare runs again on every attempt with the head that attempt
// commits on, so a decision made at the same moment is not overwritten with the lists of an older head.
func (e *Engine) commitOver(ctx context.Context, lid, layer string, man *snapshot.Manifest, refs []snapshot.ChunkRef, prepare func(head *snapshot.Manifest)) (id, replaced string, err error) {
	for attempt := 0; attempt < 3; attempt++ {
		head, err := e.API.Head(ctx, lid, layer)
		if err != nil {
			return "", "", err
		}
		// The head gives the conflict lists and the password manager entries. A head that cannot be read because of what
		// it is (gone, damaged) or that this device refuses (rollback) must not block "Make current", the way out of such
		// a state. A head that only could not be fetched does.
		var listed, parentM *snapshot.Manifest
		if head != "" {
			_, _, hm, herr := e.LoadHeadManifest(ctx, lid, layer, head)
			_, refused := IsRollback(herr)
			switch {
			case herr == nil:
				listed, parentM = hm, hm
			case refused || snapshotUnreadable(herr):
				if parentM, err = e.loadParent(ctx, lid, layer, head); err != nil {
					return "", "", err
				}
			default:
				return "", "", notRead(herr)
			}
		}
		if prepare != nil {
			prepare(listed)
		}
		// password manager entries: always the current head's, whatever version is being made current (DESIGN section 61)
		up, err := e.carryFrozen(ctx, man, parentM)
		if err != nil {
			return "", "", err
		}
		if err := e.dropUnavailableLosers(ctx, up); err != nil {
			return "", "", err
		}
		blobs := up.Blobs() // after prepare: the lists it put in decide what the commit declares
		e.stamp(up, lid, layer, head)
		raw, err := up.Marshal()
		if err != nil {
			return "", "", err
		}
		manID := e.Keys.BlobID(raw)
		ids := append(append([]string{}, blobs...), manID)
		missing, err := e.API.BlobsMissing(ctx, ids)
		if err != nil {
			return "", "", err
		}
		if err := e.uploadRefs(ctx, refs, missing); err != nil {
			return "", "", err
		}
		for _, b := range blobs {
			if missing[b] && !hasRef(refs, b) {
				return "", "", fmt.Errorf("the data of that version is no longer on the server (removed by the retention rules), so it cannot be made current")
			}
		}
		if missing[manID] {
			ct, err := e.sealManifest(raw)
			if err != nil {
				return "", "", err
			}
			if err := e.putBlobRetry(ctx, manID, ct); err != nil {
				return "", "", fmt.Errorf("upload manifest: %w", err)
			}
			e.cacheBlob(manID, ct)
		}
		req := api.CommitReq{ManifestBlob: manID, Size: up.Size(), Blobs: ids}
		if head != "" {
			h := head
			req.Base = &h
		}
		id, err := e.commit(ctx, lid, layer, req)
		var ae *api.APIError
		if errors.As(err, &ae) && ae.Status == 409 {
			continue // someone committed meanwhile: go on top of the new head
		}
		if err != nil {
			return "", "", err
		}
		e.noteCommitted(lid, layer, up)
		return id, head, nil
	}
	return "", "", errors.New("other computers kept committing to this profile; try again in a moment")
}

func hasRef(refs []snapshot.ChunkRef, id string) bool {
	for _, r := range refs {
		if r.ID == id {
			return true
		}
	}
	return false
}

// UseLocal makes this computer's copy of the linked profile sel the current version on the server (every layer it
// syncs). The browser may run (it is only read, like a normal push).
func (e *Engine) UseLocal(ctx context.Context, sel string) ([]MakeCurrentResult, error) {
	ms, err := e.Mappings(sel)
	if err != nil {
		return nil, err
	}
	if sel == "" || len(ms) == 0 {
		return nil, errors.New("name one synced profile")
	}
	if len(ms) > 1 {
		var opts []string
		for _, m := range ms {
			opts = append(opts, m.Family+": "+m.Path)
		}
		return nil, fmt.Errorf("%q is synced in more than one browser here; give the path of the copy to use (%s)", sel, strings.Join(opts, "; "))
	}
	m := ms[0]
	ctx, unlock, lerr := e.lockProfile(ctx, m)
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	e, kerr := e.scoped(ctx, m.LogicalID)
	if kerr != nil {
		return nil, kerr
	}
	if err := e.St.MkdirData(e.St.TmpDir()); err != nil {
		return nil, err
	}
	if err := e.identifyContainers(ctx, m); err != nil {
		return nil, err
	}
	st, err := e.stage(m, nil)
	if err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", m.Path, err)
	}
	defer func() { st.Cleanup() }()
	if again, err := e.alignToHead(ctx, m, st); err != nil {
		return nil, err
	} else if again {
		next, err := e.stage(m, nil)
		if err != nil {
			return nil, fmt.Errorf("snapshot %s: %w", m.Path, err)
		}
		st.Cleanup()
		st = next
	}
	for _, w := range slices.Concat(st.Warnings, st.Notes) {
		e.warnf("%s", w)
	}
	var out []MakeCurrentResult
	for _, l := range layersOf(m) {
		r, err := e.useLocalLayer(ctx, m, st, l)
		if err != nil {
			return out, fmt.Errorf("layer %s: %w", l.Name, err)
		}
		out = append(out, r)
	}
	for _, r := range out {
		if r.Layer == policy.Common {
			if _, _, man, err := e.LoadManifest(ctx, m.LogicalID, r.Layer, r.Snapshot); err == nil {
				e.noteCommittedContainers(ctx, m, man)
			}
		}
	}
	e.St.DropIndex(m.Key()) // the next push stages from scratch against the new base
	if len(out) > 0 {
		_ = e.St.SetTime("push", m.Key(), time.Now().UnixMilli())
	}
	return out, nil
}

func (e *Engine) useLocalLayer(ctx context.Context, m state.Mapping, st *snapshot.Staged, l layerSpec) (MakeCurrentResult, error) {
	res := MakeCurrentResult{Layer: l.Name, FromSource: "local"}
	base, err := e.St.Base(m.Key(), l.Name)
	if err != nil {
		return res, err
	}
	var baseM *snapshot.Manifest
	if base != "" {
		// without the base, deferred files and bookmarks would be missing from the commit: only a proven loss goes on
		if baseM, err = e.loadParent(ctx, m.LogicalID, l.Name, base); err != nil {
			return res, err
		}
	}
	man, refs, asStaged, err := e.buildOnBase(ctx, st, l, baseM)
	if err != nil {
		return res, err
	}
	// "use this computer's copy" is about what is here, held databases too
	if had, err := e.received(m, l.Name); err == nil && len(heldOf(had)) > 0 {
		putHeld(had.parts, nil)
		if err := e.setReceived(m, l.Name, had.parts); err != nil {
			return res, err
		}
	}
	asStaged()
	e.carryBase(m, st, l, man, baseM)
	merge.Carry(man, baseM, time.Now().Unix())
	e.withLook(m, man, baseM, l.Target)
	man.Stabilise(baseM)
	// the commit goes over the head, so the audit lists come from the head that attempt commits on (read again on a
	// retry): the old base would bring entries the owner resolved since back as open
	id, replaced, err := e.commitOver(ctx, m.LogicalID, l.Name, man, refs, func(hm *snapshot.Manifest) {
		if hm != nil {
			man.Decided = dropRestoredDecisions(man, merge.UnionDecided(hm.Decided))
			man.Conflicts = dropRestoredOpen(man, merge.DropDecided(hm.Conflicts, man.Decided))
		}
	})
	if err != nil {
		return res, err
	}
	raw, _ := man.Marshal()
	if err := e.St.SetBase(m.Key(), l.Name, id); err != nil {
		return res, err
	}
	e.noteRules(m, l.Name, st, man, man)
	_ = e.St.SetApplied(m.Key(), l.Name, id, manifestSum(raw))
	_ = e.St.SetPulled(m.Key(), l.Name, id)
	// what could be staged is now the current version; only what is still out was not received
	if had, err := e.received(m, l.Name); err == nil && !had.empty() {
		maps.DeleteFunc(had.parts, func(key string, _ json.RawMessage) bool { return !st.StillOut(key) })
		if err := e.setReceived(m, l.Name, had.parts); err != nil {
			return res, err
		}
	}
	res.Snapshot, res.Replaced = id, replaced
	return res, nil
}

// MakeCurrent commits the content of snapshot sid of (lid, layer) as the layer's new current version. It works for any
// synced profile of the account, linked here or not; nothing local is changed (the next sync applies it).
func (e *Engine) MakeCurrent(ctx context.Context, lid, layer, sid string) (*MakeCurrentResult, error) {
	if !api.ValidULID(lid) || !api.ValidULID(sid) {
		return nil, errors.New("invalid profile or snapshot id")
	}
	if layer != "common" && layer != "firefox" && layer != "waterfox" {
		return nil, fmt.Errorf("unknown layer %q", layer)
	}
	return e.makeCurrent(ctx, lid, layer, sid)
}

// makeCurrent is MakeCurrent for any layer the server holds (BringBack).
func (e *Engine) makeCurrent(ctx context.Context, lid, layer, sid string) (*MakeCurrentResult, error) {
	e, kerr := e.scoped(ctx, lid)
	if kerr != nil {
		return nil, kerr
	}
	_, _, src, err := e.LoadManifest(ctx, lid, layer, sid)
	if err != nil {
		return nil, fmt.Errorf("load snapshot %s: %w", sid, err)
	}
	var cerr error
	id, replaced, err := e.commitOver(ctx, lid, layer, src, nil, func(hm *snapshot.Manifest) {
		keepHeadDecisions(hm, src)
		cerr = e.keepCeiling(ctx, hm, src)
	})
	if cerr != nil && err == nil {
		e.warnf("the container numbers of the replaced version could not be kept: %v", cerr)
	}
	if err != nil {
		return nil, err
	}
	return &MakeCurrentResult{Layer: layer, Snapshot: id, Replaced: replaced, FromSource: sid}, nil
}

// keepHeadDecisions makes a manifest that is about to replace the head carry the head's decisions: the open list loses
// every entry decided on either side (and twins), and the decided list is the union. Without it an old snapshot that
// listed a conflict the owner resolved since would bring it back as open. When the head cannot be read (hm is nil, a
// refused rollback) the manifest keeps its own lists minus what its own decided list covers.
func keepHeadDecisions(hm, src *snapshot.Manifest) {
	dec := merge.UnionDecided(src.Decided)
	open := src.Conflicts
	if hm != nil {
		dec = merge.UnionDecided(hm.Decided, src.Decided)
		open = hm.Conflicts
	}
	dec = dropRestoredDecisions(src, dec)
	src.Conflicts = dropRestoredOpen(src, merge.DropDecided(open, dec))
	src.Decided = dec
}

// dropRestoredDecisions removes the decisions whose loser is the value the manifest now holds: making a version current
// (or using this computer's copy) brings that value back on purpose, so it is a new decision and the old one must not
// stay to treat the value as lost (a stale computer's deletion of it would otherwise win silently).
func dropRestoredDecisions(man *snapshot.Manifest, dec []snapshot.ConflictEntry) []snapshot.ConflictEntry {
	var out []snapshot.ConflictEntry
	for _, d := range dec {
		if cur, ok := currentValue(man, d); ok && string(cur) != "null" && merge.IsListedLoser([]snapshot.ConflictEntry{d}, d.Kind, d.Key, cur) {
			continue
		}
		out = append(out, d)
	}
	return out
}

// dropUnavailableLosers removes the open file-conflict entries whose losing content the server no longer has (retention
// removed it). Such an entry can no longer be swapped in, and keeping it would make every commit of the layer fail on the
// blob it declares. Content the manifest itself uses is never touched: a missing one stays an error.
func (e *Engine) dropUnavailableLosers(ctx context.Context, man *snapshot.Manifest) error {
	content := map[string]bool{}
	for _, f := range man.FileEntries() {
		for _, c := range f.Chunks {
			content[c] = true
		}
	}
	var ids []string
	for _, c := range man.Conflicts {
		for _, f := range c.OtherFiles() {
			for _, id := range f.Chunks {
				if !content[id] {
					ids = append(ids, id)
				}
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	missing, err := e.API.BlobsMissing(ctx, ids)
	if err != nil {
		return err
	}
	if len(missing) == 0 {
		return nil
	}
	var keep []snapshot.ConflictEntry
	for _, c := range man.Conflicts {
		drop := false
		for _, f := range c.OtherFiles() {
			for _, id := range f.Chunks {
				if missing[id] && !content[id] {
					drop = true
				}
			}
		}
		if drop {
			e.warnf("the saved other version of %s is no longer on the server (retention removed it), so its conflict entry was dropped", c.Key)
			continue
		}
		keep = append(keep, c)
	}
	man.Conflicts = keep
	return nil
}

// dropRestoredOpen removes the open entries whose loser is the value the manifest now holds (the value was brought back on
// purpose, so there is nothing left to choose between).
func dropRestoredOpen(man *snapshot.Manifest, open []snapshot.ConflictEntry) []snapshot.ConflictEntry {
	var out []snapshot.ConflictEntry
	for _, c := range open {
		if cur, ok := currentValue(man, c); ok && string(cur) != "null" && merge.IsListedLoser([]snapshot.ConflictEntry{c}, c.Kind, c.Key, cur) {
			continue
		}
		out = append(out, c)
	}
	return out
}
