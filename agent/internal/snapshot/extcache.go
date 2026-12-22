package snapshot

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"foxsync/internal/policy"
)

const extStoragePrefix = "storage/default/moz-extension+++"

// splitExtStorageRel splits "storage/default/moz-extension+++<uuid>[^attrs]/<below>" into the
// UUID and the path below the origin directory. ok is false for any other path.
func splitExtStorageRel(rel string) (uuid, below string, ok bool) {
	// without letter case: on Windows "Storage/..." is the same folder, and the guard of a restore must see it
	if len(rel) < len(extStoragePrefix) || !strings.EqualFold(rel[:len(extStoragePrefix)], extStoragePrefix) {
		return "", "", false
	}
	dir, below, found := strings.Cut(rel[len("storage/default/"):], "/")
	if !found || below == "" {
		return "", "", false
	}
	uuid, _, _ = strings.Cut(dir[len("moz-extension+++"):], "^")
	return strings.ToLower(uuid), below, true
}

// uuidToIDMap inverts the extension id -> UUID map of a profile.
func uuidToIDMap(uuids map[string]string) map[string]string {
	out := make(map[string]string, len(uuids))
	for id, u := range uuids {
		out[strings.ToLower(u)] = id
	}
	return out
}

// extStorageExcluded reports the policy's extidb rule (PF-3) that excludes the extension storage
// file rel (a profile-relative path), given the profile's UUID -> extension id map. Nil when the
// file is kept or is not extension storage.
func extStorageExcluded(pol *policy.Policy, uuidToID map[string]string, rel string) *policy.Rule {
	uuid, below, ok := splitExtStorageRel(rel)
	if !ok {
		return nil
	}
	id := uuidToID[uuid]
	if id == "" {
		return nil
	}
	return pol.ExtDBRule(id, below)
}

// ExcludedExt is the extension storage of one extension that the policy leaves out of snapshots.
type ExcludedExt struct {
	ID        string
	Databases []string // names of the excluded IndexedDB databases
	Files     int
	Bytes     int64
	// PasswordManager: the whole storage is left out, not just a cache (DESIGN section 61); Databases is empty.
	PasswordManager bool
}

// ExcludedExtStorage scans the profile for extension storage that the policy's extidb rules skip,
// grouped by extension id, largest first. It only reads directory metadata.
func ExcludedExtStorage(profileDir string, pol *policy.Policy) []ExcludedExt {
	if pol == nil {
		return nil
	}
	u2id := uuidToIDMap(LocalUUIDs(profileDir))
	if len(u2id) == 0 {
		return nil
	}
	base := filepath.Join(profileDir, "storage", "default")
	ents, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	byID := map[string]*ExcludedExt{}
	dbs := map[string]map[string]bool{}
	for _, de := range ents {
		if !de.IsDir() || !strings.HasPrefix(de.Name(), "moz-extension+++") {
			continue
		}
		root := filepath.Join(base, de.Name())
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return nil
			}
			r, err := filepath.Rel(profileDir, p)
			if err != nil {
				return nil
			}
			rel := filepath.ToSlash(r)
			uuid, _, _ := splitExtStorageRel(rel)
			id := u2id[uuid]
			secret := policy.IsPasswordManager(id)
			rule := extStorageExcluded(pol, u2id, rel)
			if rule == nil && !secret {
				return nil
			}
			x := byID[id]
			if x == nil {
				x = &ExcludedExt{ID: id, PasswordManager: secret}
				byID[id] = x
				dbs[id] = map[string]bool{}
			}
			if fi, err := d.Info(); err == nil {
				x.Bytes += fi.Size()
			}
			x.Files++
			if !secret {
				dbs[id][rule.DBName()] = true
			}
			return nil
		})
	}
	out := make([]ExcludedExt, 0, len(byID))
	for id, x := range byID {
		for n := range dbs[id] {
			x.Databases = append(x.Databases, n)
		}
		sort.Strings(x.Databases)
		out = append(out, *x)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bytes != out[j].Bytes {
			return out[i].Bytes > out[j].Bytes
		}
		return out[i].ID < out[j].ID
	})
	return out
}
