package engine

import (
	"context"
	"strings"

	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// A commit whose answer never arrives (the connection drops, the computer is shut down) may still have been stored. The
// base then stays behind this computer's own push, and its next edit of the same value looks like a change that competes
// with that push: a conflict of one computer with itself. So the local manifest is remembered before every commit and
// forgotten once the answer is known; the next push looks for the commit in the history first.

// pendingLayer is the name the record is stored under, next to the layer's folded record.
func pendingLayer(layer string) string { return layer + ".pending" }

// notePending remembers raw (this computer's manifest) as being committed with manifest blob manID on top of base.
func (e *Engine) notePending(m state.Mapping, layer, base, manID string, raw []byte) {
	e.saveFolded(m, pendingLayer(layer), orNone(base), manID, raw)
}

func (e *Engine) dropPending(m state.Mapping, layer string) {
	e.St.DropFolded(m.Key(), pendingLayer(layer))
}

// settlePending finds out what became of a commit whose answer was lost. When the history holds it, this computer's state
// is brought to where the answer would have brought it: the base for a plain push, the folded record for a merge.
func (e *Engine) settlePending(ctx context.Context, m state.Mapping, layer, base, head string) error {
	rec, ok := e.St.Folded(m.Key(), pendingLayer(layer))
	if !ok {
		return nil
	}
	man, raw := e.loadFolded(m, pendingLayer(layer), orNone(base))
	if man == nil {
		e.dropPending(m, layer) // the base moved since, or the record cannot be used
		return nil
	}
	cur := head
	for i := 0; i < 1000 && cur != "" && cur != base; i++ {
		s, err := e.API.GetSnapshot(ctx, cur)
		if IsLostBase(err) {
			break
		}
		if err != nil {
			return err // not known yet: ask again next time rather than guess
		}
		if s.ManifestBlob == rec.Snapshot {
			if err := e.settleReceived(ctx, m, layer, base, man); err != nil {
				return err
			}
			e.St.NoteManifest(cur, s.ManifestBlob)
			if e.Keys.BlobID(raw) == rec.Snapshot { // a plain push: the snapshot is this computer's own state
				if err := e.St.SetBase(m.Key(), layer, cur); err != nil {
					return err
				}
				_ = e.St.SetApplied(m.Key(), layer, cur, manifestSum(raw))
			} else {
				e.saveFolded(m, layer, base, cur, raw)
			}
			break
		}
		if s.ParentID == nil {
			break
		}
		cur = *s.ParentID
	}
	e.dropPending(m, layer)
	return nil
}

// settleReceived does for the record of what was never received (DESIGN section 60) what the answer would have done: what
// this computer's side of the commit (man) held differently from its base is in the history now.
func (e *Engine) settleReceived(ctx context.Context, m state.Mapping, layer, base string, man *snapshot.Manifest) error {
	had, err := e.received(m, layer)
	if err != nil || len(had.parts) == 0 {
		return err
	}
	baseM, _ := e.loadFolded(m, layer, orNone(base))
	if baseM == nil && base != "" {
		if _, _, baseM, err = e.LoadManifest(ctx, m.LogicalID, layer, base); err != nil {
			if snapshotUnreadable(err) {
				return nil
			}
			return err
		}
	}
	for key := range had.parts {
		if !strings.HasPrefix(key, heldPrefix) && !snapshot.SamePart(key, man.Part(key), baseM.Part(key)) {
			had.parts[key] = man.Part(key)
		}
	}
	return e.setReceived(m, layer, had.parts)
}
