package snapshot

import (
	"os"
	"path/filepath"
	"strings"

	"foxsync/internal/policy"
)

// A database and its blob files are a unit (DESIGN sections 63 and 70): a snapshot never takes a unit that does not fit
// together, and an apply never writes one over a unit that does.

// idbUnit splits a storage key "attrs|idb/N.sqlite" or "attrs|idb/N.files/<id>" into its unit "attrs|idb/N" and the file
// id ("" for the database itself). ok is false for other keys.
func idbUnit(key string) (unit, id string, ok bool) {
	attrs, rel, _ := strings.Cut(key, "|")
	name, rest, below := strings.Cut(strings.TrimPrefix(rel, "idb/"), "/")
	switch {
	case !strings.HasPrefix(rel, "idb/"):
	case !below && strings.HasSuffix(name, ".sqlite"):
		return attrs + "|idb/" + strings.TrimSuffix(name, ".sqlite"), "", true
	case strings.HasSuffix(name, ".files") && isFileID(rest):
		return attrs + "|idb/" + strings.TrimSuffix(name, ".files"), rest, true
	}
	return "", "", false
}

// dropBrokenUnits takes out of the staged extension records the blob files their database does not list, and every unit
// whose database lists a file that is not staged (or whose database could not be staged): CarryDeferred keeps the base's.
func (s *Staged) dropBrokenUnits(profileDir string, uuids map[string]string) {
	for id, ext := range s.Exts {
		staged := map[string]bool{} // unit -> has its database
		for k := range ext.Storage {
			if unit, fid, ok := idbUnit(k); ok {
				staged[unit] = staged[unit] || fid == ""
			}
		}
		for _, k := range s.deferredExt[id] {
			if unit, fid, ok := idbUnit(k); ok && fid == "" {
				s.breakUnit(id, unit)
			}
		}
		for unit, hasDB := range staged {
			if !hasDB {
				continue
			}
			attrs, rel, _ := strings.Cut(unit, "|")
			dbRel := "storage/default/moz-extension+++" + uuids[id] + attrs + "/" + rel + ".sqlite"
			db := ext.Storage[unit+".sqlite"].StagePath // the copy that will be uploaded
			if db == "" {
				db = filepath.Join(profileDir, filepath.FromSlash(dbRel))
			}
			listed, ok := idbList(db)
			if !ok {
				continue
			}
			for k := range ext.Storage {
				if u, fid, ok := idbUnit(k); ok && u == unit && fid != "" && !listed[fid] {
					delete(ext.Storage, k)
				}
			}
			for fid := range listed {
				if ext.Storage[unit+".files/"+fid] == nil {
					s.breakUnit(id, unit)
					s.Deferred = append(s.Deferred, DeferredFile{Rel: dbRel, Target: ext.Target, Broken: true,
						Reason: "the add-on's database lists a file that is missing; see foxsync doctor"})
					break
				}
			}
		}
		for k := range ext.Storage {
			if unit, _, ok := idbUnit(k); ok && s.broken[id][unit] {
				delete(ext.Storage, k)
			}
		}
	}
}

func (s *Staged) breakUnit(id, unit string) {
	if s.broken == nil {
		s.broken = map[string]map[string]bool{}
	}
	if s.broken[id] == nil {
		s.broken[id] = map[string]bool{}
	}
	s.broken[id][unit] = true
}

// carryBroken gives man the base's version of every unit that was left out as a whole.
func (s *Staged) carryBroken(man, base *Manifest) {
	for id, units := range s.broken {
		rec, brec := man.Extensions[id], base.Extensions[id]
		if rec == nil || brec == nil {
			continue
		}
		for k := range rec.Storage {
			if unit, _, ok := idbUnit(k); ok && units[unit] {
				delete(rec.Storage, k)
			}
		}
		for k, e := range brec.Storage {
			if unit, _, ok := idbUnit(k); ok && units[unit] {
				if rec.Storage == nil {
					rec.Storage = map[string]FileEntry{}
				}
				rec.Storage[k] = e
			}
		}
	}
}

// unitFit looks at the units of one extension record before it is written over the folders prefix+attrs. skip: keys
// that are not written (files their database does not list; all of a broken unit where this profile's own fits together).
// keep: the local files of those latter units, and of local broken units the record does not have at all.
func unitFit(in ApplyInput, id, prefix string, storage map[string]FileEntry) (skip map[string]bool, keep []string, warnings []string, err error) {
	skip = map[string]bool{}
	tmp, err := os.MkdirTemp("", "foxsync-idb-")
	if err != nil {
		return nil, nil, nil, err
	}
	defer os.RemoveAll(tmp)
	has := map[string]bool{}
	for k, e := range storage {
		unit, fid, ok := idbUnit(k)
		if !ok || fid != "" {
			continue
		}
		attrs, rel, _ := strings.Cut(k, "|")
		if in.Pol.ExtDBRule(id, rel) != nil {
			continue
		}
		has[unit] = true
		probe := filepath.Join(tmp, "db.sqlite")
		if err := writeEntry(in, probe, rel, e, policy.Result{}); err != nil {
			return nil, nil, nil, err
		}
		listed, ok := idbList(probe)
		if !ok {
			continue
		}
		missing := false
		for n := range listed {
			_, there := storage[unit+".files/"+n]
			missing = missing || !there
		}
		for other := range storage {
			if u, n, ok := idbUnit(other); ok && u == unit && n != "" && !listed[n] {
				skip[other] = true
			}
		}
		if !missing {
			continue
		}
		local := filepath.Join(in.ProfileDir, filepath.FromSlash(prefix+attrs+"/"+rel))
		p, ok := inspectIDB(local)
		if !ok || len(p.Missing) > 0 {
			continue // nothing better here: what the snapshot has is taken
		}
		for other := range storage {
			if u, _, ok := idbUnit(other); ok && u == unit {
				skip[other] = true
			}
		}
		keep = append(keep, unitFiles(local)...)
		warnings = append(warnings, "kept an add-on's data as it is on this computer: the synced version of it is incomplete")
	}
	profile := filepath.Clean(in.ProfileDir)
	for _, p := range InspectAddonData(profile) {
		attrs, ok := strings.CutPrefix("storage/default/"+p.Origin, prefix)
		if ok && len(p.Missing) > 0 && !has[attrs+"|idb/"+strings.TrimSuffix(filepath.Base(p.DB), ".sqlite")] {
			keep = append(keep, unitFiles(filepath.Join(profile, filepath.FromSlash(p.DB)))...)
		}
	}
	return skip, keep, warnings, nil
}

// unitFiles are a database, its journals and its blob files.
func unitFiles(db string) []string {
	out := []string{db, db + "-wal", db + "-shm", db + "-journal"}
	ents, _ := os.ReadDir(filesDir(db))
	for _, de := range ents {
		out = append(out, filepath.Join(filesDir(db), de.Name()))
	}
	return out
}
