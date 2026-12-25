package engine

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// File index glue (PF-1, see snapshot/index.go). The index is only trusted when the environment it
// was written in is unchanged, and only ever written after a push in which every layer ended as
// "local == base" (pushed, unchanged or behind).

// errStaleIndex: a chunk the index vouched for could not be produced (the file changed, the staged
// bytes do not exist, the server lost the blob). The push is redone once without the index.
var errStaleIndex = errors.New("file index is stale")

// indexEnv fingerprints policy, key, platform versions, profile path and layer names.
func (e *Engine) indexEnv(m state.Mapping) string {
	pol, _ := json.Marshal(e.Pol)
	plat := e.PlatformVersions()
	var pk []string
	for k, v := range plat {
		pk = append(pk, k+"="+v)
	}
	sort.Strings(pk)
	pj, _ := json.Marshal(pk)
	var names []string
	for _, l := range layersOf(m) {
		names = append(names, l.Name+":"+l.Target)
	}
	// An HMAC under the profile key: changes with the key, reveals nothing about it.
	kfp := e.Keys.BlobID([]byte("foxsync file index env v1"))
	return snapshot.IndexEnv(m.Path, string(pol), string(pj), kfp, joinComma(names))
}

func (e *Engine) loadIndex(m state.Mapping) *snapshot.FileIndex {
	if isChromium(m) {
		return nil // the few files of a Chromium profile are staged every time
	}
	return snapshot.LoadIndex(e.St.IndexPath(m.Key()), e.indexEnv(m))
}

// fastUnchanged answers a push without staging when the stat walk proves nothing changed since the
// last successful push: every layer is then "local == base" and only the heads need a look.
func (e *Engine) fastUnchanged(ctx context.Context, m state.Mapping, idx *snapshot.FileIndex) ([]LayerResult, bool) {
	if idx == nil || !idx.Complete {
		return nil, false
	}
	for _, l := range layersOf(m) {
		note, ok := idx.Layers[l.Name]
		if !ok {
			return nil, false
		}
		if base, err := e.St.Base(m.Key(), l.Name); err != nil || base != note.Base {
			return nil, false
		}
	}
	live, _ := inUse(m.Path)
	if !snapshot.IndexUnchanged(m.Path, e.Pol, idx, live) {
		return nil, false
	}
	var out []LayerResult
	heads := e.headsAhead(ctx, m)
	for _, l := range layersOf(m) {
		note := idx.Layers[l.Name]
		head, err := heads(l.Name)
		if err != nil {
			return nil, false // let the normal path report the error
		}
		// a held database: a new head, or a browser that reads it now, needs a look (section 77)
		if had, err := e.received(m, l.Name); err == nil {
			for _, h := range heldOf(had) {
				if head != note.Base || h.readable(m.Path) {
					return nil, false
				}
			}
		}
		r := LayerResult{Layer: l.Name, Head: head, Files: note.Files, Bytes: note.Bytes, Status: StUnchanged}
		switch {
		case note.Base == "":
			r.Detail = "layer is empty locally"
		case head != "" && head != note.Base:
			r.Status = StBehind
			r.Detail = "remote has a newer snapshot"
		case head != "":
			// a merge that had nothing to add to the head and is not on this disk yet (see pushLayer)
			if folded, _ := e.loadFolded(m, l.Name, note.Base); folded != nil {
				r.Status = StBehind
				r.Detail = "remote has a newer snapshot"
			}
		}
		e.nothingWaits(m, l.Name)
		out = append(out, r)
	}
	return out, true
}

// recordIndex stores the index of a stage after a push, or removes it when the push left any
// layer in a state other than "local == base".
func (e *Engine) recordIndex(m state.Mapping, st *snapshot.Staged, results []LayerResult) {
	if isChromium(m) {
		return
	}
	if Waiting(results) {
		return // what waits differs from the base: the last index stays, so that unchanged files are still not read
	}
	for _, r := range results {
		if r.Status != StPushed && r.Status != StUnchanged && r.Status != StBehind {
			e.St.DropIndex(m.Key())
			return
		}
	}
	idx := st.Index(e.indexEnv(m))
	for _, r := range results {
		base, err := e.St.Base(m.Key(), r.Layer)
		if err != nil {
			e.St.DropIndex(m.Key())
			return
		}
		idx.Layers[r.Layer] = snapshot.LayerNote{Base: base, Files: r.Files, Bytes: r.Bytes}
	}
	if len(idx.Layers) != len(layersOf(m)) {
		e.St.DropIndex(m.Key())
		return
	}
	if err := snapshot.SaveIndex(e.St.IndexPath(m.Key()), idx); err != nil {
		e.St.DropIndex(m.Key())
	}
}
