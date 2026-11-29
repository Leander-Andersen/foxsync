package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"foxsync/internal/api"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Layer states reported by push.
const (
	StPushed    = "pushed"    // committed a new snapshot
	StUnchanged = "unchanged" // nothing changed locally and local base == remote head
	StBehind    = "behind"    // nothing changed locally, but the remote head is newer
	StConflict  = "conflict"  // local changes and the remote head moved (409)
)

type LayerResult struct {
	Layer    string
	Status   string
	Snapshot string // pushed: new snapshot id
	Head     string // remote head (conflict/behind)
	Detail   string
}

// ConflictError is returned (after all layers were tried) when any layer conflicted.
type ConflictError struct{ Layers []LayerResult }

func (c *ConflictError) Error() string {
	var parts []string
	for _, l := range c.Layers {
		parts = append(parts, fmt.Sprintf("%s (remote head %s)", l.Layer, l.Head))
	}
	return "conflict: the remote head moved on " + joinComma(parts) + "; local state left untouched (merge arrives in a later phase; `foxsync pull` then `foxsync restore` takes the remote side)"
}

func joinComma(p []string) string {
	out := ""
	for i, s := range p {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// PushProfile snapshots the local profile and commits every changed layer.
func (e *Engine) PushProfile(ctx context.Context, m state.Mapping) ([]LayerResult, error) {
	if !api.ValidULID(m.LogicalID) {
		return nil, errors.New("mapping has an invalid logical profile id")
	}
	pol := e.Pol
	if err := e.St.MkdirData(e.St.TmpDir()); err != nil {
		return nil, err
	}
	st, err := snapshot.Stage(m.Path, e.St.TmpDir(), pol)
	if err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", m.Path, err)
	}
	defer st.Cleanup()
	for _, w := range st.Warnings {
		e.warnf("%s", w)
	}
	var results []LayerResult
	var conflicts []LayerResult
	for _, l := range layersOf(m) {
		r, err := e.pushLayer(ctx, m, st, l)
		if err != nil {
			return results, fmt.Errorf("layer %s: %w", l.Name, err)
		}
		results = append(results, r)
		if r.Status == StConflict {
			conflicts = append(conflicts, r)
		}
	}
	if len(conflicts) > 0 {
		return results, &ConflictError{Layers: conflicts}
	}
	return results, nil
}

func (e *Engine) pushLayer(ctx context.Context, m state.Mapping, st *snapshot.Staged, l layerSpec) (LayerResult, error) {
	res := LayerResult{Layer: l.Name}
	head, err := e.API.Head(ctx, m.LogicalID, l.Name)
	if err != nil {
		return res, err
	}
	res.Head = head
	base, err := e.St.Base(m.LogicalID, l.Name)
	if err != nil {
		return res, err
	}
	var baseRaw []byte
	var baseM *snapshot.Manifest
	if base != "" {
		if _, baseRaw, baseM, err = e.LoadManifest(ctx, base); err != nil {
			return res, fmt.Errorf("load base %s: %w", base, err)
		}
	}
	man, refs, err := snapshot.BuildLayer(st, l.Name, l.Target, e.Keys)
	if err != nil {
		return res, err
	}
	man.Stabilise(baseM)
	raw, err := man.Marshal()
	if err != nil {
		return res, err
	}
	switch {
	case baseM != nil && e.sameAsBase(m, l.Name, base, raw, baseRaw):
		// no local change since base
		if head != "" && head != base {
			res.Status = StBehind
			res.Detail = "remote has a newer snapshot"
		} else {
			res.Status = StUnchanged
		}
		return res, nil
	case base == "" && len(man.Files) == 0 && len(man.Prefs) == 0 && man.Bookmarks == nil:
		res.Status = StUnchanged
		res.Detail = "layer is empty locally"
		return res, nil
	}

	// Upload the blobs the server lacks. This is also done when the commit is about to lose a
	// race: a later merge can reuse them.
	manID := e.Keys.BlobID(raw)
	ids := make([]string, 0, len(refs)+1)
	for _, r := range refs {
		ids = append(ids, r.ID)
	}
	ids = append(ids, manID)
	missing, err := e.API.BlobsMissing(ctx, ids)
	if err != nil {
		return res, err
	}
	for _, r := range refs {
		if !missing[r.ID] {
			continue
		}
		pt, err := r.Read()
		if err != nil {
			return res, err
		}
		if e.Keys.BlobID(pt) != r.ID {
			return res, errors.New("staged file changed while uploading")
		}
		ct, err := e.Keys.SealBlob(pt)
		if err != nil {
			return res, err
		}
		if err := e.API.PutBlob(ctx, r.ID, ct); err != nil {
			return res, fmt.Errorf("upload blob %s: %w", r.ID[:8], err)
		}
	}
	if missing[manID] {
		ct, err := e.Keys.SealBlob(raw)
		if err != nil {
			return res, err
		}
		if err := e.API.PutBlob(ctx, manID, ct); err != nil {
			return res, fmt.Errorf("upload manifest: %w", err)
		}
	}

	req := api.CommitReq{ManifestBlob: manID, Size: man.Size(), Blobs: append(man.Blobs(), manID)}
	if base != "" {
		req.Base = &base
	}
	id, err := e.API.Commit(ctx, m.LogicalID, l.Name, req)
	if err != nil {
		var ae *api.APIError
		if errors.As(err, &ae) && ae.Status == 409 {
			remote := ""
			if ae.Head != nil {
				remote = *ae.Head
			}
			res.Head = remote
			mid, merr := e.Merger.Resolve(ctx, e, Conflict{ProfileID: m.LogicalID, Layer: l.Name, Base: base, RemoteHead: remote, Local: man})
			if merr != nil {
				if !errors.Is(merr, ErrConflict) {
					return res, merr
				}
				res.Status = StConflict
				res.Detail = "409: remote head is " + remote + ", our base is " + orNone(base)
				return res, nil
			}
			id = mid
		} else {
			return res, err
		}
	}
	if err := e.St.SetBase(m.LogicalID, l.Name, id); err != nil {
		return res, err
	}
	_ = e.St.SetApplied(m.LogicalID, l.Name, id, manifestSum(raw))
	res.Status = StPushed
	res.Snapshot = id
	res.Head = id
	return res, nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func manifestSum(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// sameAsBase says whether the local manifest equals what this device last synced for the
// layer: byte-identical to the base snapshot's manifest, or identical to the fingerprint taken
// right after the base was restored.
func (e *Engine) sameAsBase(m state.Mapping, layer, base string, raw, baseRaw []byte) bool {
	if bytes.Equal(raw, baseRaw) {
		return true
	}
	sid, sum, err := e.St.Applied(m.LogicalID, layer)
	return err == nil && sid == base && sum != "" && sum == manifestSum(raw)
}
