package snapshot

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"foxsync/internal/policy"
)

// Seen is how the syncable files of a profile looked (stat only) right before they were staged. An apply that belongs to
// a sync compares it with the disk: what changed after it was read is in no snapshot, and the apply would write over it
// (DESIGN section 75).
type Seen struct{ files map[string]string }

// TakeSeen takes the picture. A SQLite database counts with its -wal and -journal, but not with the -shm, which reading
// the database already rewrites.
func TakeSeen(profileDir string, pol *policy.Policy, chromium bool) (*Seen, error) {
	s := &Seen{files: map[string]string{}}
	add := func(rel string, fi fs.FileInfo) {
		sig, _ := sigOf(fi) // no inode and ctime outside Linux: size and time remain
		s.files[rel] = fmt.Sprint(fi.Size(), fi.ModTime().UnixNano(), sig)
	}
	walk := Walk
	if chromium {
		walk = WalkChromium
	}
	err := walk(profileDir, pol, func(rel, abs string, fi fs.FileInfo, _ policy.Result) error {
		add(rel, fi)
		if chromium || policy.IsSQLiteName(rel) {
			for _, x := range []string{"-wal", "-journal"} {
				if sfi, err := os.Lstat(abs + x); err == nil && sfi.Size() > 0 {
					add(rel+x, sfi)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	rules, _ := os.ReadDir(filepath.Join(profileDir, "extension-dnr")) // synced but not walked (dnr.go)
	for _, de := range rules {
		if fi, err := de.Info(); err == nil && strings.HasSuffix(de.Name(), dnrExt) {
			add(dnrDir+de.Name(), fi)
		}
	}
	return s, nil
}

// Changed names one file that is different now, "" when there is none.
func (s *Seen) Changed(now *Seen) string {
	for rel, sig := range now.files {
		if s.files[rel] != sig {
			return rel
		}
	}
	for rel := range s.files {
		if _, ok := now.files[rel]; !ok {
			return rel
		}
	}
	return ""
}
