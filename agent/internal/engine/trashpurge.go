package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PurgeTrash removes the entries of the trash directory dir that were trashed more than keep ago and returns the
// names it removed. This is the only place where foxsync really deletes something, and only when the owner set a
// retention (`foxsync settings --trash-days N`). It is deliberately narrow:
//   - only real directories directly inside dir are removed, and the sidecar "<entry>.foxsync.json" with them;
//     symbolic links (as the trash directory itself or as an entry) are never followed or removed;
//   - the age comes from the stamp the trash put into the entry's name; an entry whose name carries no valid
//     stamp is left alone, as is anything newer than keep;
//   - os.RemoveAll does not follow symbolic links inside an entry.
//
// A failure on one entry is returned (joined) and does not stop the others.
func PurgeTrash(dir string, keep time.Duration, now time.Time) ([]string, error) {
	if keep <= 0 {
		return nil, nil
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil, nil // no trash (or a symlink / file in its place): nothing to do
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var removed []string
	var errs []error
	for _, d := range ents {
		name := d.Name()
		if !d.IsDir() || d.Type()&os.ModeSymlink != 0 || strings.HasSuffix(name, trashMetaSuffix) || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			continue
		}
		at, ok := trashStamp(name)
		if !ok || now.Sub(at) < keep {
			continue
		}
		p := filepath.Join(dir, name)
		if fi, err := os.Lstat(p); err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if err := os.RemoveAll(p); err != nil {
			errs = append(errs, err)
			continue
		}
		if fi, err := os.Lstat(p + trashMetaSuffix); err == nil && fi.Mode().IsRegular() {
			_ = os.Remove(p + trashMetaSuffix)
		}
		removed = append(removed, name)
	}
	return removed, errors.Join(errs...)
}

// trashStamp reads the time the trash put in front of an entry name: <yyyymmdd-hhmmss>-<family>-<dir>[-n].
func trashStamp(name string) (time.Time, bool) {
	parts := strings.SplitN(name, "-", 4)
	if len(parts) != 4 {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("20060102-150405", parts[0]+"-"+parts[1], time.Local)
	return t, err == nil
}
