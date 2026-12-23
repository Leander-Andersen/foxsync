package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

const permissionsDB = "permissions.sqlite"

// entryFile writes the content of a manifest entry to path.
func (e *Engine) entryFile(ctx context.Context, f snapshot.FileEntry, path string) error {
	var all []byte
	for _, id := range f.Chunks {
		b, err := e.blob(ctx, id)
		if err != nil {
			return err
		}
		all = append(all, b...)
	}
	return os.WriteFile(path, all, 0o600)
}

// permissionsOnBase prepares the staged permissions.sqlite against the base of the push (DESIGN section 73): a
// permanent permission a timed row stands over is still there, a file that lost every row is damaged, and one that
// says the same as the base is the base's file (new visit times and dates are no change).
func (e *Engine) permissionsOnBase(ctx context.Context, st *snapshot.Staged, l layerSpec, baseM *snapshot.Manifest) {
	f := st.Files[permissionsDB]
	if f == nil || !f.Permissions || f.StagePath == "" || f.Target != l.Target || baseM == nil {
		return
	}
	b, ok := baseM.Files[permissionsDB]
	if !ok {
		return
	}
	base := f.StagePath + ".base"
	defer os.Remove(base)
	if e.entryFile(ctx, b, base) != nil {
		return
	}
	was, ok1 := places.ReadPerms(base)
	is, ok2 := places.ReadPerms(f.StagePath)
	if !ok1 || !ok2 {
		return
	}
	if places.Restore(is, was, f.Timed) {
		e.warnf("permissions.sqlite in the profile holds no site permission at all: taken for damaged, the synced ones are kept")
	}
	if places.EqualPerms(is, was) {
		if fsutil.Rename(base, f.StagePath) != nil {
			return
		}
	} else {
		now, _ := places.ReadPerms(f.StagePath)
		if places.EqualPerms(is, now) {
			return
		}
		canon := f.StagePath + ".restored"
		if !places.WritePerms(f.StagePath, is) || places.Backup(f.StagePath, canon) != nil || fsutil.Rename(canon, f.StagePath) != nil {
			return
		}
	}
	if fi, err := os.Stat(f.StagePath); err == nil {
		f.Size, f.Plain, f.SrcPath = fi.Size(), false, ""
	}
}

// swapPermissions is "use other side" for a permission conflict: only the site permissions the entry names change,
// every other site keeps what the merge gave it.
func (e *Engine) swapPermissions(ctx context.Context, man *snapshot.Manifest, c snapshot.ConflictEntry) error {
	gone := errors.New("the other version of those permissions is no longer available")
	cur, has := man.Files[c.Key]
	other, ok := c.OtherFile()
	if !has || !ok {
		return gone
	}
	if err := e.St.MkdirData(e.St.TmpDir()); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(e.St.TmpDir(), "perm-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	a, b, out := filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "out")
	if err := e.entryFile(ctx, cur, a); err != nil {
		return err
	}
	if err := e.entryFile(ctx, other, b); err != nil {
		return err
	}
	have, ok1 := places.ReadPerms(a)
	want, ok2 := places.ReadPerms(b)
	if !ok1 || !ok2 {
		return gone
	}
	for _, part := range c.Parts {
		origin, typ, _ := strings.Cut(part, " ")
		k := places.PermKey{Origin: origin, Type: typ}
		if p, ok := want[k]; ok {
			p.Modified = time.Now().UnixMilli() // chosen now: the newest
			have[k] = p
		} else {
			delete(have, k)
		}
	}
	if !places.WritePerms(a, have) {
		return errors.New("the permissions could not be written")
	}
	if err := places.Backup(a, out); err != nil {
		return err
	}
	content, err := os.ReadFile(out)
	if err != nil {
		return err
	}
	id := e.Keys.BlobID(content)
	ct, err := e.Keys.SealBlob(content)
	if err != nil {
		return err
	}
	if err := e.putBlobRetry(ctx, id, ct); err != nil {
		return err
	}
	cur.Chunks, cur.Size, cur.MTime = []string{id}, int64(len(content)), time.Now().Unix()
	man.Files[c.Key] = cur
	return nil
}
