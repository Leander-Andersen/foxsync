package engine

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/textsafe"
)

// Permanent deletion from the trash (the GUI's "Delete permanently" / "Empty trash", `foxsync trash purge`). It only
// ever removes folders that sit directly inside foxsync's own trash directory:
//   - the entry name is a single plain path element (no separators, no "." / ".."), and the folder is a real
//     directory, not a symbolic link;
//   - the trash directory itself must be a real directory, not a link to somewhere else;
//   - the resolved path must still be inside the resolved trash directory;
//   - os.RemoveAll does not follow symbolic links inside an entry.
//
// Every removal is written to the daemon log ("trash: ...") with the entry and the number of bytes freed.

// audit appends one content-free line to the daemon log.
func (e *Engine) audit(msg string, kv ...any) {
	f, err := e.St.DaemonLog()
	if err != nil {
		return
	}
	defer f.Close()
	var sb strings.Builder
	fmt.Fprintf(&sb, "ts=%s level=info msg=%q", time.Now().UTC().Format(time.RFC3339), "trash: "+msg)
	for i := 0; i+1 < len(kv); i += 2 {
		v := fmt.Sprint(kv[i+1])
		if len(v) > 200 {
			v = textsafe.Cut(v, 200)
		}
		fmt.Fprintf(&sb, " %v=%q", kv[i], v)
	}
	sb.WriteByte('\n')
	_, _ = io.WriteString(f, sb.String())
}

// removeTrashEntry validates and removes one entry (and its sidecar) inside trash. It returns the bytes freed.
func removeTrashEntry(trash, entry string) (int64, error) {
	if entry == "" || entry == "." || entry == ".." || strings.ContainsAny(entry, `/\`) || strings.HasSuffix(entry, trashMetaSuffix) {
		return 0, fmt.Errorf("%q is not a trash entry name", entry)
	}
	if fi, err := os.Lstat(trash); err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return 0, errors.New("the trash folder is not a plain folder; nothing was removed")
	}
	realTrash, err := filepath.EvalSymlinks(trash)
	if err != nil {
		return 0, err
	}
	p := filepath.Join(trash, entry)
	if filepath.Dir(p) != filepath.Clean(trash) {
		return 0, fmt.Errorf("%q is outside the trash", entry)
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return 0, err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return 0, fmt.Errorf("%q is not a plain folder in the trash; left alone", entry)
	}
	rp, err := filepath.EvalSymlinks(p)
	if err != nil {
		return 0, err
	}
	if rel, err := filepath.Rel(realTrash, rp); err != nil || rel != entry {
		return 0, fmt.Errorf("%q does not resolve to a folder inside the trash; left alone", entry)
	}
	size := dirSize(p)
	if err := os.RemoveAll(p); err != nil {
		return 0, err
	}
	if sfi, err := os.Lstat(p + trashMetaSuffix); err == nil && sfi.Mode().IsRegular() {
		_ = os.Remove(p + trashMetaSuffix)
	}
	return size, nil
}

// PurgeTrashEntry permanently deletes one trashed profile folder (sel: entry name, or the profile's name when it is
// unambiguous). It returns the entry that was removed and the bytes freed.
func (e *Engine) PurgeTrashEntry(sel string) (*TrashEntry, int64, error) {
	t, err := e.selectTrash(sel)
	if err != nil {
		return nil, 0, err
	}
	n, err := removeTrashEntry(e.St.TrashDir(), t.Entry)
	if err != nil {
		e.audit("permanent delete refused", "entry", t.Entry, "err", err)
		return nil, 0, err
	}
	e.audit("permanently deleted", "entry", t.Entry, "name", t.Name, "family", t.Family, "bytes", n)
	return &t, n, nil
}

// PurgeAllTrash permanently deletes every trashed profile folder that ListTrash shows. A failure on one entry does
// not stop the others; the removed entries are returned together with the joined errors.
func (e *Engine) PurgeAllTrash() ([]TrashEntry, int64, error) {
	list, err := e.ListTrash()
	if err != nil {
		return nil, 0, err
	}
	var done []TrashEntry
	var total int64
	var errs []error
	for _, t := range list {
		n, err := removeTrashEntry(e.St.TrashDir(), t.Entry)
		if err != nil {
			e.audit("permanent delete refused", "entry", t.Entry, "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", t.Entry, err))
			continue
		}
		e.audit("permanently deleted", "entry", t.Entry, "name", t.Name, "family", t.Family, "bytes", n, "via", "empty trash")
		done = append(done, t)
		total += n
	}
	return done, total, errors.Join(errs...)
}
