package merge

import (
	"os"
	"path/filepath"

	"foxsync/internal/fsutil"
	"foxsync/internal/snapshot"
)

// stripSharedExt prepares the up to three versions (base, local, remote) of a database that all add-ons share (DESIGN
// section 61). When any of them holds rows of a password manager (an older agent wrote it), all of them are rewritten
// without those rows, the same way each time, so that versions differing only there are equal: no conflict, and nothing
// the merge commits carries the rows. When a version cannot be read, all stay as they are.
func (m *merger) stripSharedExt(es []*snapshot.FileEntry, present []bool) {
	if m.o.TmpDir != "" && fsutil.MkdirPrivate(m.o.TmpDir) != nil {
		return
	}
	dir, err := os.MkdirTemp(m.o.TmpDir, "foxsync-extdb-")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)
	paths := make([]string, len(es))
	secrets := false
	for i, e := range es {
		if !present[i] {
			continue
		}
		b, err := m.readFile(*e)
		paths[i] = filepath.Join(dir, string(rune('a'+i)))
		if err != nil || os.WriteFile(paths[i], b, 0o600) != nil {
			return
		}
		has, err := snapshot.HasPasswordManagerRows(paths[i])
		if err != nil {
			return
		}
		secrets = secrets || has
	}
	if !secrets {
		return
	}
	out := make([]snapshot.FileEntry, len(es))
	for i, e := range es {
		if !present[i] {
			continue
		}
		clean := paths[i] + ".clean"
		if snapshot.RebuildWithoutPasswordManagers(paths[i], clean) != nil {
			return
		}
		b, err := os.ReadFile(clean)
		if err != nil {
			return
		}
		out[i] = m.putFile(b, e.Mode, e.MTime)
	}
	for i := range es {
		if present[i] {
			*es[i] = out[i]
		}
	}
}
