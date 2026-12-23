package engine

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

// buildOnBase builds the local manifest of a layer for a comparison with bm (nil: nothing to compare with). A push,
// status and the fingerprint taken after an apply all use it: a step only one of them had would make their results
// differ for good, and each computer would upload in turn without a change (DESIGN section 73).
func (e *Engine) buildOnBase(ctx context.Context, st *snapshot.Staged, l layerSpec, bm *snapshot.Manifest) (*snapshot.Manifest, []snapshot.ChunkRef, error) {
	e.permissionsOnBase(ctx, st, l, bm)
	man, refs, err := snapshot.BuildLayer(st, l.Name, l.Target, e.Keys)
	if err == nil && bm != nil {
		e.sameRows(ctx, st, man, bm)
	}
	return man, refs, err
}

// sameRows gives man the base's entry for every database that differs from it in bytes only. Staging writes databases
// in one canonical form, but a base uploaded by 0.11.0-b.5 or older can hold the raw file: the same rows, other bytes,
// and no change to report (status --changes, doctor).
func (e *Engine) sameRows(ctx context.Context, st *snapshot.Staged, man, bm *snapshot.Manifest) {
	for name, v := range man.Prefs { // a setting that differs in what the browser writes itself only (DESIGN section 78)
		if b, ok := bm.Prefs[name]; ok && snapshot.SamePref(name, v, b) {
			man.Prefs[name] = b
		}
	}
	for rel, a := range man.Files {
		if b, ok := bm.Files[rel]; ok && snapshot.OwnedFile(rel) && !slices.Equal(a.Chunks, b.Chunks) && e.sameOwned(ctx, rel, st.Files[rel], b) {
			man.Files[rel] = b
			st.CopyAgain(st.Files[rel])
			continue
		}
		if b, ok := bm.Files[rel]; ok && !slices.Equal(a.Chunks, b.Chunks) && e.equalRows(ctx, st.Files[rel], b) {
			man.Files[rel] = b
			st.CopyAgain(st.Files[rel])
		}
	}
	for id, x := range man.Extensions {
		y, staged := bm.Extensions[id], st.Exts[id]
		if y == nil || staged == nil {
			continue
		}
		// databases first: a large value's file only takes the base's entry along with its database, so that one
		// snapshot never holds a database in the older format beside a value in the newer one (DESIGN section 77)
		for _, databases := range []bool{true, false} {
			for k, a := range x.Storage {
				if strings.HasSuffix(k, ".sqlite") != databases {
					continue
				}
				if unit := snapshot.StorageUnit(k); !databases && strings.Contains(unit, "|idb/") &&
					!slices.Equal(x.Storage[unit+".sqlite"].Chunks, y.Storage[unit+".sqlite"].Chunks) {
					continue
				}
				if b, ok := y.Storage[k]; ok && !slices.Equal(a.Chunks, b.Chunks) && e.equalRows(ctx, staged.Storage[k], b) {
					x.Storage[k] = b
					st.CopyAgain(staged.Storage[k])
				}
			}
		}
	}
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
	if f == nil || f.StagePath == "" || !isDatabase(f.StagePath) && !isFramed(f.StagePath) {
		return false
	}
	dir, err := os.MkdirTemp(filepath.Dir(f.StagePath), "rows-") // goes with the staged copy
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	src, dst := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	out, err := os.OpenFile(src, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false
	}
	for _, id := range base.Chunks {
		b, err := e.blob(ctx, id)
		if err == nil {
			_, err = out.Write(b)
		}
		if err != nil {
			out.Close()
			return false
		}
	}
	if out.Close() != nil {
		return false
	}
	if isFramed(f.StagePath) { // a large IndexedDB value: the same one in the newer format is no change
		if _, err := snapshot.OlderValueFile(src); err != nil {
			return false
		}
		was, err1 := os.ReadFile(src)
		is, err2 := os.ReadFile(f.StagePath)
		return err1 == nil && err2 == nil && bytes.Equal(was, is)
	}
	if !isDatabase(src) {
		return false
	}
	if f.Permissions {
		was, ok1 := places.ReadPerms(src)
		is, ok2 := places.ReadPerms(f.StagePath)
		if ok1 && ok2 {
			places.Restore(is, was, f.Timed)
			return places.EqualPerms(is, was)
		}
	}
	if _, _, err := snapshot.OlderIDB(src, nil); err != nil {
		return false
	}
	if places.SameAcrossSchemas(src, f.StagePath) {
		return true // opened or merged by a browser of another version (DESIGN section 78)
	}
	if places.BackupOwn(src, dst) != nil {
		return false
	}
	was, err1 := os.ReadFile(dst)
	is, err2 := os.ReadFile(f.StagePath)
	return err1 == nil && err2 == nil && bytes.Equal(was, is)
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
