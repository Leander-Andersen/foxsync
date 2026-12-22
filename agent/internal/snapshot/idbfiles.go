package snapshot

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"foxsync/internal/fsutil"
)

// An add-on's IndexedDB database (idb/N.sqlite) lists the blob files of idb/N.files/ in its table "file". Versions up to
// 0.11.0-b.6 could take the database from one computer and the files from another (DESIGN section 70). A file the
// database does not list ("stray") makes a later write fail; a listed file that is not there ("missing") is lost data.

// IDBProblem is one database whose blob folder does not match it.
type IDBProblem struct {
	Origin string // the storage folder, "moz-extension+++<uuid>[^attrs]"
	DB     string // profile-relative path of the database
	Stray  []string
	// Pending: the strays Firefox removes by itself at its next start (it still has a note about them in journals/).
	Pending []string
	Missing []string
}

// filesDir is the blob folder of a database file.
func filesDir(db string) string { return strings.TrimSuffix(db, ".sqlite") + ".files" }

// isFileID: the name of a blob file.
func isFileID(name string) bool {
	return name != "" && len(name) < 19 && strings.Trim(name, "0123456789") == ""
}

// openIDB opens a database of a profile without changing anything in the profile: what has a write-ahead log or a journal
// is copied to a temporary folder first. ok is false for anything that is not an IndexedDB schema known here (Firefox 25
// and 26): then nothing is concluded about its files.
func openIDB(path string) (db *sql.DB, done func(), ok bool) {
	open, tmp := path, ""
	q := url.Values{"mode": {"ro"}, "immutable": {"1"}}
	for _, side := range []string{"-wal", "-journal"} {
		if fi, err := os.Stat(path + side); err == nil && fi.Size() > 0 {
			var err error
			if tmp, err = os.MkdirTemp("", "foxsync-idb-"); err != nil {
				return nil, nil, false
			}
			open, q = filepath.Join(tmp, "db"), url.Values{}
			for _, s := range []string{"", "-wal", "-journal"} {
				if err := copyFile(path+s, open+s); err != nil && !os.IsNotExist(err) {
					_ = os.RemoveAll(tmp)
					return nil, nil, false
				}
			}
			break
		}
	}
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(open, q))
	done = func() {
		if db != nil {
			_ = db.Close()
		}
		if tmp != "" {
			_ = os.RemoveAll(tmp)
		}
	}
	var version int
	if err != nil || db.QueryRow(`PRAGMA user_version`).Scan(&version) != nil || (version>>4 != 25 && version>>4 != 26) {
		done()
		return nil, nil, false
	}
	return db, done, true
}

// listedFiles are the file ids the database lists.
func listedFiles(db *sql.DB) (map[string]bool, bool) {
	rows, err := db.Query(`SELECT CAST(id AS TEXT) FROM file`)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) != nil {
			return nil, false
		}
		out[id] = true
	}
	return out, rows.Err() == nil
}

// idbList is listedFiles of the database at path.
func idbList(path string) (map[string]bool, bool) {
	db, done, ok := openIDB(path)
	if !ok {
		return nil, false
	}
	defer done()
	return listedFiles(db)
}

// inspectIDB compares the database at path with its blob folder. ok is false when nothing can be said.
func inspectIDB(path string) (p IDBProblem, ok bool) {
	listed, ok := idbList(path)
	if !ok {
		return p, false
	}
	have := map[string]bool{}
	ents, err := os.ReadDir(filesDir(path))
	if err != nil && !os.IsNotExist(err) {
		return p, false
	}
	for _, de := range ents {
		n := de.Name()
		if !de.Type().IsRegular() || !isFileID(n) {
			continue
		}
		have[n] = true
		if !listed[n] {
			p.Stray = append(p.Stray, n)
			if _, err := os.Lstat(filepath.Join(filesDir(path), "journals", n)); err == nil {
				p.Pending = append(p.Pending, n)
			}
		}
	}
	for n := range listed {
		if !have[n] {
			p.Missing = append(p.Missing, n)
		}
	}
	slices.Sort(p.Missing)
	return p, true
}

// InspectAddonData lists the add-on databases of a profile whose blob folder does not match them. It only reads.
func InspectAddonData(profileDir string) []IDBProblem {
	var out []IDBProblem
	base := filepath.Join(profileDir, "storage", "default")
	ents, _ := os.ReadDir(base)
	for _, de := range ents {
		if !de.IsDir() || !strings.HasPrefix(de.Name(), "moz-extension+++") {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(base, de.Name(), "idb"))
		for _, f := range files {
			if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".sqlite") {
				continue
			}
			p, ok := inspectIDB(filepath.Join(base, de.Name(), "idb", f.Name()))
			if !ok || len(p.Stray)+len(p.Missing) == 0 {
				continue
			}
			p.Origin, p.DB = de.Name(), "storage/default/"+de.Name()+"/idb/"+f.Name()
			out = append(out, p)
		}
	}
	return out
}
