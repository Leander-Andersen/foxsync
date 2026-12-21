package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"foxsync/internal/api"
	"foxsync/internal/snapshot"
)

// Frozen password manager entries (DESIGN section 61). snapshot.CarryFrozen handles everything that is a manifest entry;
// here is what needs file content: the rows inside the database that all add-ons share.

// refGetter reads a chunk from this push's staged files, else from the cache or the server.
func refGetter(e *Engine, ctx context.Context, refs []snapshot.ChunkRef) func(string) ([]byte, error) {
	s := &engStore{ctx: ctx, e: e, refs: map[string]snapshot.ChunkRef{}}
	for _, r := range refs {
		s.refs[r.ID] = r
	}
	return s.Get
}

// writeEntryTo writes the content of an entry to path.
func writeEntryTo(path string, f snapshot.FileEntry, get func(string) ([]byte, error)) error {
	var out []byte
	for _, id := range f.Chunks {
		b, err := get(id)
		if err != nil {
			return err
		}
		out = append(out, b...)
	}
	return os.WriteFile(path, out, 0o600)
}

// composeEntry builds the entry of: the database content without password manager rows, plus those of rowsFrom (nil =
// none). The chunks go into the local cache (uploadCached sends them).
func (e *Engine) composeEntry(content snapshot.FileEntry, rowsFrom *snapshot.FileEntry, get func(string) ([]byte, error)) (snapshot.FileEntry, error) {
	var none snapshot.FileEntry
	if err := e.St.MkdirData(e.St.TmpDir()); err != nil {
		return none, err
	}
	dir, err := os.MkdirTemp(e.St.TmpDir(), "extdb-")
	if err != nil {
		return none, err
	}
	defer os.RemoveAll(dir)
	in, rows, out := filepath.Join(dir, "in"), "", filepath.Join(dir, "out")
	if err := writeEntryTo(in, content, get); err != nil {
		return none, err
	}
	if rowsFrom != nil {
		rows = filepath.Join(dir, "rows")
		if err := writeEntryTo(rows, *rowsFrom, get); err != nil {
			return none, err
		}
	}
	if err := snapshot.ComposeSharedDB(in, rows, out); err != nil {
		return none, fmt.Errorf("the database shared by the add-ons could not be rewritten: %w", err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		return none, err
	}
	entry, parts, err := snapshot.EntryFor(b, content.Mode, content.MTime, e.Keys.BlobID)
	if err != nil {
		return none, err
	}
	for id, pt := range parts {
		ct, err := e.Keys.SealBlob(pt)
		if err != nil {
			return none, err
		}
		e.cacheBlob(id, ct)
	}
	return entry, nil
}

// hasRows says whether the database an entry holds has password manager rows.
func (e *Engine) hasRows(f snapshot.FileEntry, get func(string) ([]byte, error)) (bool, error) {
	if err := e.St.MkdirData(e.St.TmpDir()); err != nil {
		return false, err
	}
	dir, err := os.MkdirTemp(e.St.TmpDir(), "extdb-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "db")
	if err := writeEntryTo(p, f, get); err != nil {
		return false, err
	}
	return snapshot.HasPasswordManagerRows(p)
}

// splitSharedDBs gives a manifest written by an older agent the stripped form of its shared databases, so that comparing,
// merging and restoring see what a newer agent would have uploaded. A database that cannot be read stays as it is (a
// restore still takes no rows from it).
func (e *Engine) splitSharedDBs(ctx context.Context, m *snapshot.Manifest) (changed bool) {
	get := refGetter(e, ctx, nil)
	for p, f := range m.Files {
		if _, done := m.SharedWithRows(p); done || !snapshot.IsSharedExtDB(p) {
			continue
		}
		if has, err := e.hasRows(f, get); err != nil || !has {
			continue
		}
		stripped, err := e.composeEntry(f, nil, get)
		if err != nil {
			e.warnf("%v", err)
			continue
		}
		m.SplitShared(p, stripped)
		changed = true
	}
	return changed
}

// carryFrozen is snapshot.CarryFrozen plus the shared databases: the manifest to commit on parent. made lists the chunks
// that may exist only in this computer's cache (upload them with uploadCached before the commit).
func (e *Engine) carryFrozen(ctx context.Context, man, parent *snapshot.Manifest, get func(string) ([]byte, error)) (up *snapshot.Manifest, made []string, err error) {
	up = man.CarryFrozen(parent)
	var files map[string]snapshot.FileEntry // copied from up.Files before the first change
	set := func(p string, f snapshot.FileEntry) {
		if files == nil {
			files = make(map[string]snapshot.FileEntry, len(up.Files))
			for k, v := range up.Files {
				files[k] = v
			}
		}
		files[p] = f
	}
	for p, f := range man.Files {
		if !snapshot.IsSharedExtDB(p) {
			continue
		}
		var theirs snapshot.FileEntry
		have := false
		if parent != nil {
			theirs, have = parent.SharedWithRows(p)
		}
		if !have {
			made = append(made, f.Chunks...) // a stripped version made here may be in the cache only
			// nothing to keep. Rows can still be here when an old conflict entry's version was taken: never add them
			if has, herr := e.hasRows(f, get); herr == nil && has {
				clean, cerr := e.composeEntry(f, nil, get)
				if cerr != nil {
					return nil, nil, cerr
				}
				set(p, clean)
				made = append(made, clean.Chunks...)
			}
			continue
		}
		composed := theirs
		if old := parent.Files[p]; !sameContent(old, f) { // else: nothing but their rows differ, the parent's entry stays
			if composed, err = e.composeEntry(f, &theirs, get); err != nil {
				return nil, nil, err
			}
			made = append(made, composed.Chunks...)
		}
		set(p, composed)
		if up.SharedStripped == nil {
			up.SharedStripped = map[string]snapshot.FileEntry{}
		}
		up.SharedStripped[p] = f
		made = append(made, f.Chunks...)
	}
	if files != nil {
		up.Files = files
	}
	for _, c := range up.Conflicts { // a kept other version may be a stripped database made here
		if f, ok := c.OtherFile(); ok && c.Kind == "file" && snapshot.IsSharedExtDB(c.Key) {
			made = append(made, f.Chunks...)
		}
	}
	return up, made, nil
}

func sameContent(a, b snapshot.FileEntry) bool {
	if a.Mode != b.Mode || a.Size != b.Size || len(a.Chunks) != len(b.Chunks) {
		return false
	}
	for i := range a.Chunks {
		if a.Chunks[i] != b.Chunks[i] {
			return false
		}
	}
	return true
}

// uploadCached uploads those of ids the server lacks and this computer has in its cache, and takes them out of missing.
func (e *Engine) uploadCached(ctx context.Context, ids []string, missing map[string]bool) error {
	for _, id := range ids {
		if !missing[id] {
			continue
		}
		ct, err := os.ReadFile(e.cachePath(id))
		if err != nil {
			continue
		}
		if err := e.putBlobRetry(ctx, id, ct); err != nil {
			return fmt.Errorf("upload: %w", err)
		}
		delete(missing, id)
	}
	return nil
}

// parentForCommit reads the head a commit goes on, for its frozen entries. A head that cannot be read because of what it
// is (missing data, unreadable manifest) must not block "Make current", which is the way out of such a state; a server
// that cannot be reached does.
func (e *Engine) parentForCommit(ctx context.Context, lid, layer, head string) (*snapshot.Manifest, error) {
	if head == "" {
		return nil, nil
	}
	s, err := e.API.GetSnapshot(ctx, head)
	if err != nil {
		return nil, err
	}
	_, _, m, err := e.LoadManifest(ctx, lid, layer, s.ID)
	if err != nil {
		var ae *api.APIError
		if errors.As(err, &ae) && ae.Status != 404 {
			return nil, err
		}
		e.warnf("the current snapshot cannot be read (%v); it is replaced without the password manager entries it may hold", err)
		return nil, nil
	}
	return m, nil
}
