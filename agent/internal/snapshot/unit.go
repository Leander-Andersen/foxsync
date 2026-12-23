package snapshot

import (
	"slices"
	"strings"
)

// StorageUnit names the files of an add-on's storage (a key "<attributes>|<path>") that are only valid together: an
// IndexedDB database and its blob files, the Cache storage, the localStorage. "" for a file that stands alone.
func StorageUnit(k string) string {
	attrs, rel, _ := strings.Cut(k, "|")
	top, rest, _ := strings.Cut(rel, "/")
	switch top {
	case "cache", "ls":
		return attrs + "|" + top
	case "idb":
		name, _, _ := strings.Cut(rest, "/")
		return attrs + "|idb/" + strings.TrimSuffix(strings.TrimSuffix(name, ".sqlite"), ".files")
	}
	return ""
}

// inUnit reports whether k is one of keys, or belongs to the storage unit of a database among them. A blob file that
// could not be read (too large) does not hold its database back: that database is as it is now.
func inUnit(keys []string, k string) bool {
	u := StorageUnit(k)
	for _, d := range keys {
		if d == k || u != "" && strings.HasSuffix(d, ".sqlite") && StorageUnit(d) == u {
			return true
		}
	}
	return false
}

// unitHeld reports whether the database of k's storage unit is among the deferred keys.
func unitHeld(deferred []string, k string) bool {
	u := StorageUnit(k)
	return u != "" && slices.ContainsFunc(deferred, func(d string) bool { return strings.HasSuffix(d, ".sqlite") && StorageUnit(d) == u })
}

// carryDeferredUnits takes the whole storage unit from the base when its database was locked: the others were staged
// as they are now, and a database of one moment beside blob files of another is damage that syncs on. A unit the base
// does not have is left out until a later push can stage all of it.
func (s *Staged) carryDeferredUnits(man, base *Manifest) {
	for id, deferred := range s.deferredExt {
		rec := man.Extensions[id]
		if rec == nil {
			continue
		}
		for k := range rec.Storage {
			if unitHeld(deferred, k) {
				delete(rec.Storage, k)
			}
		}
		if base == nil || base.Extensions[id] == nil {
			continue
		}
		for k, e := range base.Extensions[id].Storage {
			if unitHeld(deferred, k) || slices.Contains(deferred, k) {
				if rec.Storage == nil {
					rec.Storage = map[string]FileEntry{}
				}
				rec.Storage[k] = e
			}
		}
	}
}
