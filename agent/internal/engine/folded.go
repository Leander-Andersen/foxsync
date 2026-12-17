package engine

import (
	"sync"

	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Folded base (DESIGN section 55). When a push merged this computer's manifest L into the server's history but the
// merged state could not be written (the browser is open), the real base stays where it was. The next round stages the
// same, unchanged files and would compare them with that old base again: "changed", 409, merge, and the value the merge
// already decided against (or the owner resolved) is decided again. So the device keeps L, sealed in its state
// directory, and uses it as the comparison and merge base until the real base advances (state.SetBase clears it).

var foldedWarned sync.Map

// saveFolded records L (raw = its marshalled, stamped manifest) as folded into snap, against the real base.
func (e *Engine) saveFolded(m state.Mapping, layer, base, snap string, raw []byte) {
	if base == "" || e.Keys == nil {
		return
	}
	ct, err := e.Keys.SealBlob(raw)
	if err == nil {
		err = e.St.SetFolded(m.Key(), layer, state.Folded{Base: base, Snapshot: snap, BlobID: e.Keys.BlobID(raw), Sealed: ct})
	}
	if err != nil {
		e.warnf("could not remember the merged state of %s (%v); a conflict that was decided may be decided again", layer, err)
	}
}

// loadFolded returns L for (mapping, layer) when a record exists that was made against exactly this base. Anything
// wrong with it (unreadable, does not open, not for this base) falls back to the old behaviour, logged once.
func (e *Engine) loadFolded(m state.Mapping, layer, base string) (*snapshot.Manifest, []byte) {
	f, ok := e.St.Folded(m.Key(), layer)
	if !ok || e.Keys == nil {
		return nil, nil
	}
	if f.Base != base {
		e.St.DropFolded(m.Key(), layer) // made against a base that is no longer the real one
		return nil, nil
	}
	fail := func(why string) (*snapshot.Manifest, []byte) {
		if _, dup := foldedWarned.LoadOrStore(m.Key()+"/"+layer+"/"+f.Snapshot, true); !dup {
			e.warnf("the merged state of %s cannot be used (%s); comparing with the last synced snapshot instead", layer, why)
		}
		return nil, nil
	}
	raw, err := e.Keys.OpenBlob(f.BlobID, f.Sealed)
	if err != nil {
		return fail("does not open")
	}
	man, err := snapshot.ParseManifest(raw)
	if err != nil {
		return fail(err.Error())
	}
	return man, raw
}
