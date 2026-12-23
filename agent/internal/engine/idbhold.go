package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"foxsync/internal/merge"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// A held add-on database (DESIGN section 77): this computer's browser may not read the synced one, so it keeps its own.
// While it does, its storage unit counts as not staged: a push carries the base's entries, whatever the disk holds, so
// nothing is merged, written or said again. It is remembered beside what was not received, under "h:<id>\x00<unit>".

const heldPrefix = "h:"

type heldUnit struct {
	// Mark: the unit as this computer last really had it. What differs from it at the release was saved while held.
	Mark    map[string]snapshot.FileEntry `json:"mark,omitempty"`
	Layout  int                           `json:"layout,omitempty"`
	Version int                           `json:"version,omitempty"`
	Failed  bool                          `json:"failed,omitempty"` // not translatable: wait for another one
	DB      []string                      `json:"db,omitempty"`     // chunks of the database that is held
	Warned  bool                          `json:"warned,omitempty"`
}

func (h heldUnit) readable(profile string) bool {
	return !h.Failed && snapshot.Readable(profile, snapshot.IDBFormat{Layout: h.Layout, Version: h.Version})
}

// heldOf are the held units of a layer, by "<add-on id>\x00<unit>".
func heldOf(had receivedParts) map[string]heldUnit {
	out := map[string]heldUnit{}
	for key, v := range had.parts {
		var h heldUnit
		if k, ok := strings.CutPrefix(key, heldPrefix); ok && json.Unmarshal(v, &h) == nil {
			out[k] = h
		}
	}
	return out
}

func putHeld(parts map[string]json.RawMessage, holds map[string]heldUnit) {
	maps.DeleteFunc(parts, func(key string, _ json.RawMessage) bool { return strings.HasPrefix(key, heldPrefix) })
	for k, h := range holds {
		if b, err := json.Marshal(h); err == nil {
			parts[heldPrefix+k] = b
		}
	}
}

// unitOfMan are the files of one storage unit of an add-on in man.
func unitOfMan(man *snapshot.Manifest, id, unit string) map[string]snapshot.FileEntry {
	out := map[string]snapshot.FileEntry{}
	if man != nil && man.Extensions[id] != nil {
		for k, f := range man.Extensions[id].Storage {
			if snapshot.StorageUnit(k) == unit {
				out[k] = f
			}
		}
	}
	return out
}

// carryHeld gives man the base's entries for every held unit.
func (e *Engine) carryHeld(m state.Mapping, l layerSpec, man, baseM *snapshot.Manifest) {
	if l.Target != policy.Common {
		return
	}
	had, err := e.received(m, l.Name)
	if err != nil {
		return
	}
	for key := range heldOf(had) {
		id, unit, _ := strings.Cut(key, "\x00")
		rec := man.Extensions[id]
		if rec == nil {
			continue
		}
		c := *rec // not the staged record's map
		c.Storage = maps.Clone(rec.Storage)
		maps.DeleteFunc(c.Storage, func(k string, _ snapshot.FileEntry) bool { return snapshot.StorageUnit(k) == unit })
		if from := unitOfMan(baseM, id, unit); len(from) > 0 {
			if c.Storage == nil {
				c.Storage = map[string]snapshot.FileEntry{}
			}
			maps.Copy(c.Storage, from)
		}
		man.Extensions[id] = &c
	}
}

// checkHeld runs before a push builds on man (the local files, before anything is carried): a database of the head that
// this browser may not read is held before it is merged, and one that can be read now is released. release: the merge
// has to run so that the head's version is written; listed: what was saved here meanwhile, for the conflict list.
func (e *Engine) checkHeld(ctx context.Context, m state.Mapping, st *snapshot.Staged, l layerSpec, head, base string, man, baseM *snapshot.Manifest) (release bool, listed []snapshot.ConflictEntry, err error) {
	if l.Target != policy.Common || isChromium(m) {
		return false, nil, nil
	}
	had, err := e.received(m, l.Name)
	if err != nil {
		return false, nil, err
	}
	holds := heldOf(had)
	target := baseM
	if head != "" && head != base {
		if _, _, target, err = e.LoadHeadManifest(ctx, m.LogicalID, l.Name, head); err != nil {
			return false, nil, err
		}
	}
	if target == nil {
		return false, nil, nil
	}
	keys := map[string]bool{}
	for k := range holds {
		keys[k] = true
	}
	for id, rec := range target.Extensions {
		for k, f := range rec.Storage {
			unit := snapshot.StorageUnit(k)
			if !strings.Contains(unit, "|idb/") || k != unit+".sqlite" {
				continue
			}
			var was snapshot.FileEntry
			ok := false
			if baseM != nil && baseM.Extensions[id] != nil {
				was, ok = baseM.Extensions[id].Storage[k]
			}
			if !ok || !slices.Equal(was.Chunks, f.Chunks) {
				keys[id+"\x00"+unit] = true
			}
		}
	}
	open, _ := inUse(m.Path)
	dirty := false
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		id, unit, _ := strings.Cut(key, "\x00")
		h, held := holds[key]
		files := unitOfMan(target, id, unit)
		db, there := files[unit+".sqlite"]
		if there && (!held || !slices.Equal(h.DB, db.Chunks)) {
			f, ferr := e.idbFormat(ctx, unit, files)
			if ferr != nil {
				return false, nil, ferr
			}
			h.Layout, h.Version, h.Failed, h.DB, dirty = f.Layout, f.Version, false, db.Chunks, true
			if held {
				holds[key] = h
			}
		}
		readable := !there || h.readable(m.Path)
		switch {
		case !held && !readable:
			h.Mark, dirty = unitOfMan(baseM, id, unit), true
			holds[key] = h
		case held && readable && !open:
			release = true
			if c, ok := e.savedWhileHeld(ctx, st, man, id, unit, h.Mark); ok {
				listed = append(listed, c)
			}
		}
	}
	if dirty && len(holds) > 0 {
		if had.parts == nil {
			had.parts = map[string]json.RawMessage{}
		}
		putHeld(had.parts, holds)
		if err := e.setReceived(m, l.Name, had.parts); err != nil {
			return false, nil, err
		}
	}
	return release, listed, nil
}

// savedWhileHeld is the conflict entry for a held database that was changed here: the synced one stays in use, the local
// one is the other side, with its whole unit.
func (e *Engine) savedWhileHeld(ctx context.Context, st *snapshot.Staged, man *snapshot.Manifest, id, unit string, mark map[string]snapshot.FileEntry) (c snapshot.ConflictEntry, ok bool) {
	local := unitOfMan(man, id, unit)
	k := unit + ".sqlite"
	db, has := local[k]
	if !has {
		return c, false
	}
	same := func(key string) bool {
		a, b := local[key], mark[key]
		if slices.Equal(a.Chunks, b.Chunks) {
			return true
		}
		staged := st.Exts[id]
		return staged != nil && len(b.Chunks) > 0 && e.equalRows(ctx, staged.Storage[key], b)
	}
	if len(local) == len(mark) && !slices.ContainsFunc(slices.Collect(maps.Keys(local)), func(key string) bool { return !same(key) }) {
		return c, false
	}
	other, err := json.Marshal(db)
	if err != nil {
		return c, false
	}
	return snapshot.ConflictEntry{Kind: "extension-file", Key: id + "/" + k, Kept: "remote", Other: other, Unit: local, At: time.Now().Unix(), OtherAt: db.MTime}, true
}

// idbFormat reads the format of a database of a snapshot, its large values included.
func (e *Engine) idbFormat(ctx context.Context, unit string, files map[string]snapshot.FileEntry) (f snapshot.IDBFormat, err error) {
	dir, err := os.MkdirTemp(e.St.TmpDir(), "idb-")
	if err != nil {
		return f, err
	}
	defer os.RemoveAll(dir)
	fetch := func(path string, entry snapshot.FileEntry) error {
		out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer out.Close()
		for _, id := range entry.Chunks {
			b, err := e.blob(ctx, id)
			if err != nil {
				return err
			}
			if _, err := out.Write(b); err != nil {
				return err
			}
		}
		return out.Close()
	}
	db := filepath.Join(dir, "db")
	if err := fetch(db, files[unit+".sqlite"]); err != nil {
		return f, fmt.Errorf("read a synced add-on database: %w", err)
	}
	var missed error
	_, f, err = snapshot.OlderIDB(db, func(n string) string {
		entry, ok := files[unit+".files/"+n]
		if !ok || missed != nil {
			return ""
		}
		p := filepath.Join(dir, "value")
		if missed = fetch(p, entry); missed != nil {
			return ""
		}
		return p
	})
	if missed != nil { // its format may be the newer one: decide when it can be read
		return f, fmt.Errorf("read a value of a synced add-on database: %w", missed)
	}
	if err != nil {
		return snapshot.IDBFormat{}, nil // not translatable here: the apply decides
	}
	return f, nil
}

// noteHeld is called by noteApplied for the layer with the add-ons: the held units of parts become those this apply did
// not write. It warns once per held unit.
func (e *Engine) noteHeld(had receivedParts, parts map[string]json.RawMessage, old, applied *snapshot.Manifest, res *snapshot.ApplyResult) {
	before, now := heldOf(had), map[string]heldUnit{}
	for _, u := range res.Held {
		key := u.ID + "\x00" + u.Unit
		h, held := before[key]
		if !held {
			h.Mark = unitOfMan(old, u.ID, u.Unit)
		}
		h.Layout, h.Version, h.Failed = u.Format.Layout, u.Format.Version, u.Failed
		h.DB = unitOfMan(applied, u.ID, u.Unit)[u.Unit+".sqlite"].Chunks
		if !h.Warned {
			why := "was written by a newer browser than this one; this computer keeps its own until the browser is updated"
			if u.Failed {
				why = "could not be read; this computer keeps its own until it is saved again"
			}
			res.Warnings = append(res.Warnings, "the data of the add-on "+u.Name+" "+why)
			h.Warned = true
		}
		now[key] = h
	}
	putHeld(parts, now)
}

// addListed appends what was saved while held to the conflicts of a merge result, once.
func addListed(res *merge.Result, listed []snapshot.ConflictEntry) {
	for _, c := range listed {
		k := merge.EntryKey(c)
		if slices.ContainsFunc(slices.Concat(res.Manifest.Conflicts, res.Manifest.Decided), func(x snapshot.ConflictEntry) bool { return merge.EntryKey(x) == k }) {
			continue
		}
		res.Manifest.Conflicts = append(res.Manifest.Conflicts, c)
		res.New = append(res.New, c)
	}
}
