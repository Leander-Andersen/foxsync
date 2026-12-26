package snapshot

import (
	"io/fs"
	"path/filepath"
	"sort"

	"foxsync/internal/policy"
)

// Unnamed lists the files of a Firefox-family profile that no rule of the policy names (DESIGN section 72): they are
// not synced. Names only; nothing is read.
func Unnamed(profileDir string, pol *policy.Policy) []string {
	var out []string
	_ = filepath.WalkDir(profileDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == profileDir {
			return nil
		}
		rel, rerr := filepath.Rel(profileDir, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if pol.PruneDir(rel) {
				return filepath.SkipDir
			}
		} else if d.Type().IsRegular() && !pol.Named(rel) {
			out = append(out, rel)
		}
		return nil
	})
	sort.Strings(out)
	return out
}
