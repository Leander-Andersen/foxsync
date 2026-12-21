package engine

import (
	"context"
	"errors"
	"fmt"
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
// committed in between. The head's own manifest is never loaded: it may be the very snapshot this device refuses.
func (e *Engine) commitOver(ctx context.Context, lid, layer string, man *snapshot.Manifest, refs []snapshot.ChunkRef, blobs []string) (id, replaced string, err error) {
	for attempt := 0; attempt < 3; attempt++ {
		head, err := e.API.Head(ctx, lid, layer)
		if err != nil {
			return "", "", err
		}
		e.stamp(man, lid, layer, head)
		raw, err := man.Marshal()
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
		req := api.CommitReq{ManifestBlob: manID, Size: man.Size(), Blobs: ids}
		if head != "" {
			h := head
			req.Base = &h
		}
		id, err := e.API.Commit(ctx, lid, layer, req)
		var ae *api.APIError
		if errors.As(err, &ae) && ae.Status == 409 {
			continue // someone committed meanwhile: go on top of the new head
		}
		if err != nil {
			return "", "", err
		}
		e.noteCommitted(lid, layer, man)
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
		return nil, errors.New("name one linked profile")
	}
	if len(ms) > 1 {
		var opts []string
		for _, m := range ms {
			opts = append(opts, m.Family+": "+m.Path)
		}
		return nil, fmt.Errorf("%q is linked in more than one browser here; give the path of the copy to use (%s)", sel, strings.Join(opts, "; "))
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
	st, err := e.stage(m, nil)
	if err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", m.Path, err)
	}
	defer st.Cleanup()
	for _, w := range st.Warnings {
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
		if _, _, bm, err := e.LoadManifest(ctx, m.LogicalID, l.Name, base); err == nil {
			baseM = bm
		}
	}
	man, refs, err := snapshot.BuildLayer(st, l.Name, l.Target, e.Keys)
	if err != nil {
		return res, err
	}
	if l.Target == policy.Common && e.freshMapping(m).BookmarksPending {
		// the browser's default bookmarks are not this profile's bookmarks: keep the last synced set
		man.Bookmarks = nil
		if baseM != nil {
			man.Bookmarks = baseM.Bookmarks
		}
	}
	st.CarryDeferred(man, baseM, l.Target)
	snapshot.CarryUnstorable(man, baseM)
	merge.Carry(man, baseM, time.Now().Unix())
	// the commit goes over the head, so the audit lists come from the head: the old base would bring entries the owner
	// resolved since back as open
	if head, herr := e.API.Head(ctx, m.LogicalID, l.Name); herr == nil && head != "" {
		if _, _, hm, herr := e.LoadHeadManifest(ctx, m.LogicalID, l.Name, head); herr == nil {
			man.Conflicts = append([]snapshot.ConflictEntry(nil), hm.Conflicts...)
			man.Decided = append([]snapshot.ConflictEntry(nil), hm.Decided...)
		}
	}
	e.withLook(m, man, baseM, l.Target)
	man.Stabilise(baseM)
	id, replaced, err := e.commitOver(ctx, m.LogicalID, l.Name, man, refs, man.Blobs())
	if err != nil {
		return res, err
	}
	raw, _ := man.Marshal()
	if err := e.St.SetBase(m.Key(), l.Name, id); err != nil {
		return res, err
	}
	_ = e.St.SetApplied(m.Key(), l.Name, id, manifestSum(raw))
	_ = e.St.SetPulled(m.Key(), l.Name, id)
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
	e, kerr := e.scoped(ctx, lid)
	if kerr != nil {
		return nil, kerr
	}
	_, _, src, err := e.LoadManifest(ctx, lid, layer, sid)
	if err != nil {
		return nil, fmt.Errorf("load snapshot %s: %w", sid, err)
	}
	blobs := src.Blobs()
	e.keepHeadDecisions(ctx, lid, layer, src)
	id, replaced, err := e.commitOver(ctx, lid, layer, src, nil, blobs)
	if err != nil {
		return nil, err
	}
	return &MakeCurrentResult{Layer: layer, Snapshot: id, Replaced: replaced, FromSource: sid}, nil
}

// keepHeadDecisions makes a manifest that is about to replace the head carry the head's decisions: the open list loses
// every entry decided on either side, and the decided list is the union. Without it an old snapshot that listed a
// conflict the owner resolved since would bring it back as open. When the head cannot be read (a refused rollback) the
// manifest keeps its own lists minus what its own decided list covers.
func (e *Engine) keepHeadDecisions(ctx context.Context, lid, layer string, src *snapshot.Manifest) {
	var hm *snapshot.Manifest
	if head, err := e.API.Head(ctx, lid, layer); err == nil && head != "" {
		if _, _, m, err := e.LoadHeadManifest(ctx, lid, layer, head); err == nil {
			hm = m
		}
	}
	dec := append([]snapshot.ConflictEntry(nil), src.Decided...)
	open := src.Conflicts
	if hm != nil {
		dec = unionDecided(hm.Decided, src.Decided)
		open = hm.Conflicts
	}
	src.Conflicts = dropDecidedEntries(open, dec)
	src.Decided = dec
}

// decidedKey identifies a decision by what was decided, not by which side held it: Kept depends on who merged.
func decidedKey(c snapshot.ConflictEntry) string {
	return c.Kind + "\x00" + c.Key + "\x00" + string(c.Other)
}

func unionDecided(a, b []snapshot.ConflictEntry) []snapshot.ConflictEntry {
	var out []snapshot.ConflictEntry
	seen := map[string]bool{}
	for _, l := range [][]snapshot.ConflictEntry{a, b} {
		for _, c := range l {
			if k := decidedKey(c); !seen[k] {
				seen[k] = true
				out = append(out, c)
			}
		}
	}
	return out
}

func dropDecidedEntries(open, decided []snapshot.ConflictEntry) []snapshot.ConflictEntry {
	if len(decided) == 0 {
		return append([]snapshot.ConflictEntry(nil), open...)
	}
	dec := map[string]bool{}
	for _, c := range decided {
		dec[decidedKey(c)] = true
	}
	var out []snapshot.ConflictEntry
	for _, c := range open {
		if !dec[decidedKey(c)] {
			out = append(out, c)
		}
	}
	return out
}
