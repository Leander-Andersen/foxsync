package snapshot

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/policy"
	"foxsync/internal/testknob"
)

// addonIDB splits the path of a file of an add-on's IndexedDB: the database it belongs to and, for a file of its .files
// folder, the file id ("" for the database itself). ok is false for anything else.
func addonIDB(rel string) (db, id string, ok bool) {
	_, below, isExt := splitExtStorageRel(rel)
	rest, isIDB := strings.CutPrefix(below, "idb/")
	if !isExt || !isIDB {
		return "", "", false
	}
	name, file, nested := strings.Cut(rest, "/")
	if !nested {
		return rel, "", strings.HasSuffix(name, ".sqlite")
	}
	dir, isFiles := strings.CutSuffix(name, ".files")
	if !isFiles || !isFileID(file) {
		return "", "", false
	}
	return strings.TrimSuffix(rel, name+"/"+file) + dir + ".sqlite", file, true
}

// olderStorage brings the staged copies of the add-ons' databases to the older form (idbformat.go). A database the
// index stands in for was brought there when it was staged; its value files are only looked at again when one of them
// was copied anew.
func (s *Staged) olderStorage(profileDir string, files map[string]*StagedFile) error {
	rels := map[string]string{} // staged file -> its path, per database below
	if testknob.On() && os.Getenv("FOXSYNC_TEST_IDB_AS_IS") == "1" {
		return nil // stands in for an older agent, which uploads what the browser wrote
	}
	units := map[string]map[string]*StagedFile{}
	for rel, f := range files {
		if db, id, ok := addonIDB(rel); ok && f.StagePath != "" {
			if units[db] == nil {
				units[db] = map[string]*StagedFile{}
			}
			units[db][id] = f
			rels[db+"\x00"+id] = rel
		}
	}
	for dbRel, staged := range units {
		get := func(id string) string {
			if f := staged[id]; f != nil {
				return f.StagePath
			}
			return ""
		}
		var changed []*StagedFile
		if db := staged[""]; db != nil {
			before := sizesAndTimes(staged)
			ok, _, err := OlderIDB(db.StagePath, get)
			if err != nil {
				// the copy may be half translated: nothing of the database goes into this snapshot, the base's is carried
				s.skip(dbRel, db.Target, "could not be brought to the older database format: "+oneLineReason(err))
				for id := range staged {
					delete(files, rels[dbRel+"\x00"+id])
				}
				continue
			}
			if ok {
				after := sizesAndTimes(staged)
				for id, f := range staged {
					if id == "" || after[id] != before[id] {
						changed = append(changed, f)
					}
				}
			}
		} else if values := liveValues(filepath.Join(profileDir, filepath.FromSlash(dbRel))); values != nil {
			for id, f := range staged {
				if values[id] {
					ok, err := OlderValueFile(f.StagePath)
					if err != nil {
						return err
					}
					if ok {
						changed = append(changed, f)
					}
				}
			}
		}
		for _, f := range changed {
			fi, err := os.Stat(f.StagePath)
			if err != nil {
				return err
			}
			f.Size, f.Plain = fi.Size(), false
		}
	}
	return nil
}

func sizesAndTimes(m map[string]*StagedFile) map[string]string {
	out := map[string]string{}
	for id, f := range m {
		if fi, err := os.Stat(f.StagePath); err == nil {
			out[id] = fmt.Sprint(fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return out
}

func readOnlyDB(path string) (*sql.DB, error) {
	return sql.Open("sqlite", fsutil.SQLiteURI(path, url.Values{"mode": {"ro"}, "immutable": {"1"}}))
}

// liveValues are the ids of the value files a database in the profile lists.
func liveValues(path string) map[string]bool {
	db, err := readOnlyDB(path)
	if err != nil {
		return nil
	}
	defer db.Close()
	q, err := db.Query(`SELECT data, file_ids FROM object_data WHERE typeof(data)='integer'`)
	if err != nil {
		return nil
	}
	defer q.Close()
	out := map[string]bool{}
	for q.Next() {
		var data int64
		var ids sql.NullString
		if q.Scan(&data, &ids) == nil {
			if id, ok := externalValue(data, ids.String); ok {
				out[id] = true
			}
		}
	}
	return out
}

// Readable says whether the browser of the profile reads a database in the form f: every known form, and a newer one
// when one of its own databases has that layout (and value version) already.
func Readable(profileDir string, f IDBFormat) bool {
	if !f.Newer() {
		return true
	}
	dbs, _ := filepath.Glob(filepath.Join(profileDir, "storage", "*", "*", "idb", "*.sqlite"))
	layout, version := false, f.Version <= cloneVersion
	for _, p := range dbs {
		var h [4]byte // user_version, in the file header
		if r, err := os.Open(p); err == nil {
			if _, err := r.ReadAt(h[:], 60); err == nil || err == io.EOF {
				have := int(binary.BigEndian.Uint32(h[:]) >> 4)
				layout = layout || have >= f.Layout
				// the values of a layout this agent does not know are not read, but its browser is later than any that
				// writes an earlier layout, whatever version that one wrote
				version = version || have > max(f.Layout, idbLayoutNew)
			}
			r.Close()
		}
		if !version {
			if db, err := readOnlyDB(p); err == nil {
				have, _, _ := scanIDB(db, nil)
				version = have.Version >= f.Version
				db.Close()
			}
		}
	}
	return layout && version
}

// HeldUnit is a database an apply did not write: the profile keeps its own (DESIGN section 77).
type HeldUnit struct {
	ID, Name string // the add-on
	Unit     string // StorageUnit of its storage keys
	Format   IDBFormat
	Failed   bool // it could not be brought to the older form
}

type idbPart struct {
	key, rel, dst string
	entry         FileEntry
}

// writeIDB writes one database and its files: all of them into a folder of their own first, brought to the older form
// there, then moved into place. held (not nil): the database is in a form the browser of this profile may not read, or
// could not be translated; nothing of it was written.
func writeIDB(in ApplyInput, parts []idbPart) (held *HeldUnit, err error) {
	tmp, err := os.MkdirTemp(in.ProfileDir, ".foxsync-tmp-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	at := make([]string, len(parts))
	ids := map[string]string{}
	db := ""
	for i, p := range parts {
		at[i] = filepath.Join(tmp, strconv.Itoa(i))
		own := in
		own.written = nil // flushed below, before it is moved
		if err := writeEntry(own, at[i], p.rel, p.entry, policy.Result{}); err != nil {
			return nil, err
		}
		if _, id, ok := addonIDB(p.rel); ok && id != "" {
			ids[id] = at[i]
		} else if ok {
			db = at[i]
		}
	}
	if db != "" {
		mt, _ := os.Stat(db)
		_, f, err := OlderIDB(db, func(id string) string { return ids[id] })
		if err != nil {
			if in.warn != nil {
				in.warn("could not bring " + parts[0].rel + " to the older database format: " + oneLineReason(err))
			}
			return &HeldUnit{Failed: true}, nil
		}
		if !Readable(in.ProfileDir, f) {
			return &HeldUnit{Format: f}, nil
		}
		if mt != nil {
			_ = os.Chtimes(db, mt.ModTime(), mt.ModTime())
		}
	}
	for i, p := range parts {
		if policy.IsSQLiteName(p.rel) {
			for _, side := range []string{"-wal", "-shm", "-journal"} {
				_ = os.Remove(p.dst + side)
			}
		}
		if err := os.Chtimes(at[i], timeUnix(p.entry.MTime), timeUnix(p.entry.MTime)); err != nil {
			return nil, err
		}
		if err := flushFile(at[i]); err != nil { // the old database goes now: the new one must be on the disk
			return nil, err
		}
		if err := fsutil.Rename(at[i], p.dst); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// leftoverAge is how old a temporary file has to be before it is taken for one a cut off restore left.
const leftoverAge = time.Hour

// RemoveLeftovers removes what a restore that was cut off (crash, power) left in a profile: its folders, and its
// temporary files next to the files they were to replace. The browser must be closed and the profile locked: a restore
// under way uses them.
func RemoveLeftovers(profileDir string) {
	ents, _ := os.ReadDir(profileDir)
	for _, de := range ents {
		if de.IsDir() && strings.HasPrefix(de.Name(), policy.TempPrefix) {
			_ = os.RemoveAll(filepath.Join(profileDir, de.Name()))
		}
	}
	_ = filepath.WalkDir(profileDir, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if de.IsDir() {
			rel, _ := filepath.Rel(profileDir, p)
			rel = filepath.ToSlash(rel)
			// caches and the storage of websites: large, and no restore writes there
			if rel == "cache2" || rel == "startupCache" || strings.HasPrefix(rel, "storage/") && rel != "storage/default" &&
				!strings.HasPrefix(rel, "storage/default/moz-extension+++") {
				return filepath.SkipDir
			}
			return nil
		}
		if de.Type().IsRegular() && strings.HasPrefix(de.Name(), policy.TempPrefix) {
			if fi, err := de.Info(); err == nil && time.Since(fi.ModTime()) > leftoverAge {
				_ = os.Remove(p)
			}
		}
		return nil
	})
}

// addonName is what the add-on calls itself, for a warning.
func addonName(id string, r *ExtRecord) string {
	var l struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(r.Entry["defaultLocale"], &l) == nil && l.Name != "" {
		return l.Name
	}
	return id
}
