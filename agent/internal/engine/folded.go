package engine

import (
	"context"
	"encoding/json"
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

// foldedEnvelope is what gets sealed: L plus the identity it was made for, so a record file that was copied or swapped
// (another base, layer or profile) is recognised when it is opened, not only by the unsealed fields next to it.
type foldedEnvelope struct {
	Base     string          `json:"base"`
	Layer    string          `json:"layer"`
	Profile  string          `json:"profile"`
	Manifest json.RawMessage `json:"manifest"`
}

// saveFolded records L (raw = its marshalled, stamped manifest) as folded into snap, against the real base
// (orNone for a layer that has none yet).
func (e *Engine) saveFolded(m state.Mapping, layer, base, snap string, raw []byte) {
	if base == "" || e.Keys == nil {
		return
	}
	env, err := json.Marshal(foldedEnvelope{Base: base, Layer: layer, Profile: m.LogicalID, Manifest: raw})
	var ct []byte
	if err == nil {
		ct, err = e.Keys.SealBlob(env)
	}
	if err == nil {
		err = e.St.SetFolded(m.Key(), layer, state.Folded{Base: base, Snapshot: snap, BlobID: e.Keys.BlobID(env), Sealed: ct})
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
		return nil, nil // made against a base that is no longer the real one; SetBase (under the lock) removes it
	}
	fail := func(why string) (*snapshot.Manifest, []byte) {
		if _, dup := foldedWarned.LoadOrStore(m.Key()+"/"+layer+"/"+f.Snapshot, true); !dup {
			e.warnf("the merged state of %s cannot be used (%s); comparing with the last synced snapshot instead", layer, why)
		}
		return nil, nil
	}
	env, err := e.Keys.OpenBlob(f.BlobID, f.Sealed)
	if err != nil {
		return fail("does not open")
	}
	var fe foldedEnvelope
	if json.Unmarshal(env, &fe) != nil || fe.Base != base || fe.Layer != layer || fe.Profile != m.LogicalID {
		return fail("made for another base, layer or profile")
	}
	raw := []byte(fe.Manifest)
	man, err := snapshot.ParseManifest(raw)
	if err != nil {
		return fail(err.Error())
	}
	return man, raw
}

// Waits says whether something of layer is still to be written into this profile: the head is another snapshot than the
// base, or it is the base and a merge that added nothing to it was not applied yet (DESIGN section 60).
func (e *Engine) Waits(ctx context.Context, m state.Mapping, layer, base, head string) bool {
	if head == "" || head != base {
		return head != ""
	}
	if _, there := e.St.Folded(m.Key(), layer); !there {
		return false
	}
	// opened, not only looked for: a sync ignores a record that does not open, and would be asked for again forever
	s, err := e.scoped(ctx, m.LogicalID)
	if err != nil {
		return false
	}
	folded, _ := s.loadFolded(m, layer, base)
	return folded != nil
}
