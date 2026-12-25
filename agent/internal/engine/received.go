package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// An apply leaves a file alone that is in no snapshot (DESIGN section 60). The layer's base moves on all the same, so
// what the copy last really had of that file is remembered, and is its base for that file when it can be staged again:
// unchanged here it receives the newer version, changed on both sides it is a normal merge.

// receivedParts is the record of one layer. unknown: there is a record that cannot be used.
type receivedParts struct {
	parts   map[string]json.RawMessage
	unknown bool
}

func (r receivedParts) empty() bool { return !r.unknown && len(r.parts) == 0 }

func (e *Engine) received(m state.Mapping, layer string) (receivedParts, error) {
	v, err := e.St.Received(m.Key(), layer)
	if err != nil || v == "" {
		return receivedParts{}, err
	}
	id, b64, _ := strings.Cut(v, ":")
	ct, err := base64.StdEncoding.DecodeString(b64)
	var pt []byte
	if err == nil {
		pt, err = e.Keys.OpenBlob(id, ct)
	}
	var parts map[string]json.RawMessage
	if err == nil {
		err = json.Unmarshal(pt, &parts)
	}
	if err != nil || len(parts) == 0 {
		e.warnf("what %s last received of some files cannot be read; differences there are kept as conflicts", m.Path)
		return receivedParts{unknown: true}, nil
	}
	return receivedParts{parts: parts}, nil
}

func (e *Engine) setReceived(m state.Mapping, layer string, parts map[string]json.RawMessage) error {
	if len(parts) == 0 {
		return e.St.SetReceived(m.Key(), layer, "")
	}
	pt, err := json.Marshal(parts)
	if err != nil {
		return err
	}
	ct, err := e.Keys.SealBlob(pt)
	if err != nil {
		return err
	}
	return e.St.SetReceived(m.Key(), layer, e.Keys.BlobID(pt)+":"+base64.StdEncoding.EncodeToString(ct))
}

// basesBefore loads what each layer of an apply stood on. It is asked for before the first write: when that request failed
// afterwards, the new files were on the disk with the old base, and read as changes made here. A base that is gone for good
// is left out: "had nothing", which can only end in keeping both.
func (e *Engine) basesBefore(ctx context.Context, m state.Mapping, applied map[string]string) (map[string]*snapshot.Manifest, error) {
	olds := map[string]*snapshot.Manifest{}
	for _, l := range layersOf(m) {
		base, _ := e.St.Base(m.Key(), l.Name)
		if _, ok := applied[l.Name]; !ok || base == "" {
			continue
		}
		old, _ := e.loadFolded(m, l.Name, base)
		if old == nil {
			var err error
			if old, err = e.syncedBefore(ctx, m, l.Name); err != nil {
				return nil, err
			}
		}
		if old != nil {
			olds[l.Name] = old
		}
	}
	return olds, nil
}

// syncedBefore loads the snapshot layer was last synced with, for an apply that replaces it. Nil: there is none, or it can
// never be read here.
func (e *Engine) syncedBefore(ctx context.Context, m state.Mapping, layer string) (*snapshot.Manifest, error) {
	base, _ := e.St.Base(m.Key(), layer)
	if base == "" {
		return nil, nil
	}
	_, _, man, err := e.LoadManifest(ctx, m.LogicalID, layer, base)
	if err == nil {
		return man, nil
	}
	var newer *snapshot.NewerFormatError
	if snapshotUnreadable(err) || errors.As(err, &newer) {
		return nil, nil
	}
	return nil, fmt.Errorf("the last synced snapshot of %s cannot be loaded, nothing was changed: %w", layer, err)
}

// noteApplied updates the records after an apply of applied, before the bases move: what was written is received, what
// was kept stays as it was before (the earlier record, else the base of the layer, from olds).
func (e *Engine) noteApplied(m state.Mapping, applied map[string]string, layers, olds map[string]*snapshot.Manifest, res *snapshot.ApplyResult) error {
	unsynced := res.Unreceived
	uuids := snapshot.LocalUUIDs(m.Path)
	for _, l := range layersOf(m) {
		if _, ok := applied[l.Name]; !ok {
			continue
		}
		had, err := e.received(m, l.Name)
		if err != nil {
			return err
		}
		held := layers[l.Target] != nil && l.Target == policy.Common && len(res.Held) > 0
		old := olds[l.Name]
		kept := append(slices.Clip(res.KeptPaths), removedBehindLinks(m.Path, uuids, old, layers[l.Target])...)
		if had.empty() && len(kept) == 0 && len(unsynced) == 0 && !held {
			continue
		}
		parts := map[string]json.RawMessage{}
		for _, key := range snapshot.KeptKeys(kept, uuids, old, layers[l.Target], had.parts) {
			v, ok := had.parts[key]
			switch {
			case ok:
			case had.unknown:
				v = snapshot.NoEntry
			default:
				v = old.Part(key)
			}
			parts[key] = v
		}
		// A file that is not synced was not received, whatever the base listed: should a later policy name it, its
		// absence here is no deletion (DESIGN section 72).
		for _, rel := range unsynced {
			if _, ok := layers[l.Target].Files[rel]; ok {
				parts["f:"+rel] = snapshot.NoEntry
			}
		}
		if l.Target == policy.Common {
			e.noteHeld(had, parts, old, layers[l.Target], res)
		}
		if err := e.setReceived(m, l.Name, parts); err != nil {
			return fmt.Errorf("remember what was not received: %w", err)
		}
	}
	return nil
}

// removedBehindLinks are the paths the applied snapshot no longer has but that lie behind a link here, so nothing was
// removed: not received either, or a real folder there again would bring them back.
func removedBehindLinks(profile string, uuids map[string]string, old, applied *snapshot.Manifest) []string {
	if old == nil || applied == nil {
		return nil
	}
	var out []string
	gone := func(rel string) {
		if fsutil.LinkAt(profile, rel) != "" {
			out = append(out, rel)
		}
	}
	for rel := range old.Files {
		if _, ok := applied.Files[rel]; !ok {
			gone(rel)
		}
	}
	for id, r := range old.Extensions {
		now := applied.Extensions[id]
		if now == nil {
			gone("extensions/" + id + ".xpi")
			continue
		}
		for k := range r.Storage {
			if _, ok := now.Storage[k]; !ok {
				attrs, rel, _ := strings.Cut(k, "|")
				gone("storage/default/moz-extension+++" + uuids[id] + attrs + "/" + rel)
			}
		}
	}
	return out
}

// mergeBase is the base a push of this layer has to merge on because of what was never received, nil when the ordinary
// base will do. released are the keys that differ from the snapshot base and can be told again; man is the local
// manifest, baseM the ordinary base. settle: baseM is the stored base, so a key that equals it has been received.
func (e *Engine) mergeBase(m state.Mapping, st *snapshot.Staged, l layerSpec, man, baseM *snapshot.Manifest, settle bool) (eff *snapshot.Manifest, had receivedParts, released []string, err error) {
	had, err = e.received(m, l.Name)
	if err == nil && baseM != nil {
		e.noteRules(m, l.Name, st, man, baseM)
		if !had.unknown {
			e.unreceivedRules(m, st, l.Name, man, baseM, &had)
		}
	}
	if err != nil || had.empty() || baseM == nil {
		return nil, had, nil, err
	}
	if had.unknown {
		return baseM.WithoutContent(), had, nil, nil
	}
	use := map[string]json.RawMessage{}
	dropped := false
	for key, v := range had.parts {
		if strings.HasPrefix(key, heldPrefix) {
			continue
		}
		if st.StillOut(key) || (key == "bookmarks" && l.Target == policy.Common && e.freshMapping(m).BookmarksPending) {
			continue
		}
		if !snapshot.SamePart(key, man.Part(key), baseM.Part(key)) {
			use[key] = v
			released = append(released, key)
		} else if settle {
			delete(had.parts, key)
			dropped = true
		}
	}
	if dropped {
		if err := e.setReceived(m, l.Name, had.parts); err != nil {
			return nil, had, nil, err
		}
	}
	if len(use) == 0 {
		return nil, had, nil, nil
	}
	return baseM.WithParts(use), had, released, nil
}
