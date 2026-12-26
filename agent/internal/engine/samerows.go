package engine

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"

	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

// buildOnBase builds the local manifest of a layer for a comparison with bm (nil: nothing to compare with). A push,
// status and the fingerprint taken after an apply all use it: a step only one of them had would make their results
// differ for good, and each computer would upload in turn without a change (DESIGN section 73). asStaged puts this
// computer's own entries back where bm's stood in for them in the newer database format: for a push that happens anyway.
func (e *Engine) buildOnBase(ctx context.Context, st *snapshot.Staged, l layerSpec, bm *snapshot.Manifest) (man *snapshot.Manifest, refs []snapshot.ChunkRef, asStaged func(), err error) {
	e.permissionsOnBase(ctx, st, l, bm)
	man, refs, err = snapshot.BuildLayer(st, l.Name, l.Target, e.Keys)
	var back []func()
	if err == nil && bm != nil {
		back = e.sameRows(ctx, st, man, bm)
	}
	return man, refs, func() {
		for _, f := range back {
			f()
		}
	}, err
}

// sameRows gives man the base's entry for every database that differs from it in bytes only. Staging writes databases
// in one canonical form, but a base uploaded by 0.11.0-b.5 or older can hold the raw file: the same rows, other bytes,
// and no change to report (status --changes, doctor). back undoes it where the base's entry is in the newer format.
func (e *Engine) sameRows(ctx context.Context, st *snapshot.Staged, man, bm *snapshot.Manifest) (back []func()) {
	for name, v := range man.Prefs { // a setting that differs in what the browser writes itself only (DESIGN section 78)
		if b, ok := bm.Prefs[name]; ok && snapshot.SamePref(name, v, b) {
			man.Prefs[name] = b
		}
	}
	for rel, a := range man.Files {
		b, ok := bm.Files[rel]
		if !ok || slices.Equal(a.Chunks, b.Chunks) {
			continue
		}
		if snapshot.OwnedFile(rel) && e.sameOwned(ctx, rel, st.Files[rel], b) {
			man.Files[rel] = b
			st.CopyAgain(st.Files[rel])
			continue
		}
		if same, newer := e.compareRows(ctx, st.Files[rel], b); same {
			man.Files[rel] = b
			st.CopyAgain(st.Files[rel])
			if newer {
				back = append(back, func() { man.Files[rel] = a })
			}
		}
	}
	for id, x := range man.Extensions {
		y, staged := bm.Extensions[id], st.Exts[id]
		if y == nil || staged == nil {
			continue
		}
		for k, a := range x.Storage {
			b, ok := y.Storage[k]
			if !ok || slices.Equal(a.Chunks, b.Chunks) {
				continue
			}
			if same, newer := e.compareRows(ctx, staged.Storage[k], b); same {
				x.Storage[k] = b
				st.CopyAgain(staged.Storage[k])
				if newer {
					back = append(back, func() { x.Storage[k] = a })
				}
			}
		}
	}
	return back
}

// sameOwned says whether the file differs from the base's entry in fields the browser owns only.
func (e *Engine) sameOwned(ctx context.Context, rel string, f *snapshot.StagedFile, base snapshot.FileEntry) bool {
	if f == nil {
		return false
	}
	path := f.StagePath
	if path == "" {
		path = f.SrcPath
	}
	is, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var was []byte
	for _, id := range base.Chunks {
		b, err := e.blob(ctx, id)
		if err != nil {
			return false
		}
		was = append(was, b...)
	}
	c := snapshot.OwnedCanon(rel, is)
	return c != nil && bytes.Equal(c, snapshot.OwnedCanon(rel, was))
}

// equalRows says whether the staged database holds the same rows as the base's entry. false also when that cannot be
// found out.
func (e *Engine) equalRows(ctx context.Context, f *snapshot.StagedFile, base snapshot.FileEntry) bool {
	same, _ := e.compareRows(ctx, f, base)
	return same
}

// compareRows is equalRows; newer says that the base's entry is in the newer database format (DESIGN section 77).
func (e *Engine) compareRows(ctx context.Context, f *snapshot.StagedFile, base snapshot.FileEntry) (same, newer bool) {
	if f == nil || f.StagePath == "" || !isDatabase(f.StagePath) && !isFramed(f.StagePath) {
		return false, false
	}
	dir, err := os.MkdirTemp(filepath.Dir(f.StagePath), "rows-") // goes with the staged copy
	if err != nil {
		return false, false
	}
	defer os.RemoveAll(dir)
	src, dst := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	out, err := os.OpenFile(src, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, false
	}
	for _, id := range base.Chunks {
		b, err := e.blob(ctx, id)
		if err == nil {
			_, err = out.Write(b)
		}
		if err != nil {
			out.Close()
			return false, false
		}
	}
	if out.Close() != nil {
		return false, false
	}
	if isFramed(f.StagePath) { // a large IndexedDB value: the same one in the newer format is no change
		newer, err = snapshot.OlderValueFile(src)
		if err != nil {
			return false, false
		}
		return sameContent(src, f.StagePath), newer
	}
	if !isDatabase(src) {
		return false, false
	}
	if f.Permissions {
		was, ok1 := places.ReadPerms(src)
		is, ok2 := places.ReadPerms(f.StagePath)
		if ok1 && ok2 {
			places.Restore(is, was, f.Timed)
			return places.EqualPerms(is, was), false
		}
	}
	newer, _, err = snapshot.OlderIDB(src, nil)
	if err != nil {
		return false, false
	}
	if places.SameAcrossSchemas(src, f.StagePath) {
		return true, false // opened or merged by a browser of another version (DESIGN section 78)
	}
	if places.BackupOwn(src, dst) != nil {
		return false, false
	}
	return sameContent(dst, f.StagePath), newer
}

// sameContent compares two files piece by piece: a large value can be hundreds of megabytes.
func sameContent(a, b string) bool {
	x, err := os.Open(a)
	if err != nil {
		return false
	}
	defer x.Close()
	y, err := os.Open(b)
	if err != nil {
		return false
	}
	defer y.Close()
	p, q := make([]byte, 1<<16), make([]byte, 1<<16)
	for {
		n, errA := io.ReadFull(x, p)
		k, errB := io.ReadFull(y, q)
		if n != k || !bytes.Equal(p[:n], q[:k]) {
			return false
		}
		if errA != nil || errB != nil {
			end := func(err error) bool { return err == io.EOF || err == io.ErrUnexpectedEOF }
			return end(errA) && end(errB)
		}
	}
}

func isDatabase(path string) bool { return startsWith(path, "SQLite format 3\x00") }

// isFramed: a snappy framed stream, as a large IndexedDB value is stored.
func isFramed(path string) bool { return startsWith(path, "\xff\x06\x00\x00sNaPpY") }

func startsWith(path, magic string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, len(magic))
	_, err = io.ReadFull(f, b)
	return err == nil && string(b) == magic
}
