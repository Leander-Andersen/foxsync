package snapshot

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"foxsync/internal/places"
	"foxsync/internal/policy"
)

// Same are the files of the profile that already hold what an apply would write: it leaves them alone, and they need no
// place in the backup (DESIGN section 87).
type Same struct {
	Files     map[string]bool // paths in the profile; of a database also its -wal, -shm and -journal
	Bookmarks bool            // places.sqlite has the synced bookmarks
}

// SameFiles compares the layers with have, the same layers as built from the profile a moment ago. The profile must not
// have changed since.
func SameFiles(profile string, layers, have map[string]*Manifest, bookmarks *places.Tree) *Same {
	s := &Same{Files: map[string]bool{}}
	same := func(rel string, a, b FileEntry) bool {
		if a.Size != b.Size || !slices.Equal(a.Chunks, b.Chunks) {
			return false
		}
		sig, ok := SigOfPath(filepath.Join(profile, filepath.FromSlash(rel)))
		return ok && SameMode(sig, ClampFileMode(a.Mode))
	}
	add := func(rel string) {
		s.Files[rel] = true
		if policy.IsSQLiteName(rel) {
			for _, side := range []string{"-wal", "-shm", "-journal"} {
				s.Files[rel+side] = true
			}
		}
	}
	uuids := LocalUUIDs(profile)
	for target, m := range layers {
		h := have[target]
		if h == nil {
			continue
		}
		for rel, e := range m.Files {
			if he, ok := h.Files[rel]; ok && rel != "prefs.js" && rel != "extensions.json" && same(rel, e, he) {
				add(rel)
			}
		}
		for id, r := range m.Extensions {
			hr := h.Extensions[id]
			if hr == nil || !ValidExtID(id) {
				continue
			}
			if xpi := "extensions/" + id + ".xpi"; r.XPI != nil && hr.XPI != nil && same(xpi, *r.XPI, *hr.XPI) {
				add(xpi)
			}
			u := uuids[id]
			if !uuidRE.MatchString(u) {
				continue
			}
			differs := map[string]bool{} // storage units with any difference: a database and its files go together
			local := map[string]string{}
			for key, e := range r.Storage {
				attrs, rel, err := SplitStorageKey(key)
				if err != nil {
					continue
				}
				local[key] = "storage/default/moz-extension+++" + u + attrs + "/" + rel
				if he, ok := hr.Storage[key]; !ok || !same(local[key], e, he) {
					delete(local, key)
					differs[StorageUnit(key)] = true
				}
			}
			for key := range hr.Storage {
				if _, ok := r.Storage[key]; !ok {
					differs[StorageUnit(key)] = true
				}
			}
			for key, rel := range local {
				if unit := StorageUnit(key); unit == "" || !differs[unit] {
					add(rel)
				}
			}
		}
	}
	if h := have[policy.Common]; h != nil && h.Bookmarks != nil && bookmarks != nil {
		s.Bookmarks = reflect.DeepEqual(h.Bookmarks.Nodes, bookmarks.Nodes)
	}
	return s
}

func (s *Same) file(rel string) bool { return s != nil && s.Files[rel] }

// LeftAlone says whether an apply with this leaves the file rel as it is. common: the common layer is applied, whose
// bookmarks are written into places.sqlite.
func (s *Same) LeftAlone(rel string, common bool) bool {
	db, _, _ := strings.Cut(rel, "-")
	return s.file(rel) && rel != "containers.json" && (db != "places.sqlite" || !common || s.Bookmarks)
}
