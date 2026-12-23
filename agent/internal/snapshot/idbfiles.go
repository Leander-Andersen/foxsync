package snapshot

import (
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"foxsync/internal/fsutil"
)

// An add-on's IndexedDB database (idb/N.sqlite) lists the blob files of idb/N.files/ in its table "file". Versions up to
// 0.11.0-b.6 could take the database from one computer and the files from another. foxsync only reports this (doctor,
// DESIGN section 70); it changes nothing.

// IDBProblem is one database whose blob folder does not match it.
type IDBProblem struct {
	Origin string // the storage folder, "moz-extension+++<uuid>[^attrs]"
	DB     string // profile-relative path of the database
	// Stray: files the database does not list and Firefox has no note to remove.
	Stray   []string
	Missing []string
}

// filesDir is the blob folder of a database file.
func filesDir(db string) string { return strings.TrimSuffix(db, ".sqlite") + ".files" }

// isFileID: the name of a blob file.
func isFileID(name string) bool {
	return name != "" && len(name) < 19 && strings.Trim(name, "0123456789") == ""
}

// listedFiles are the file ids the database at path lists. What has a write-ahead log or a journal is copied to a
// temporary folder first, so nothing in the profile changes. ok is false when nothing can be said: unreadable, or not an
// IndexedDB schema known here (Firefox 25 to 27).
func listedFiles(path string) (ids map[string]bool, ok bool) {
	open := path
	q := url.Values{"mode": {"ro"}, "immutable": {"1"}}
	for _, side := range []string{"-wal", "-journal"} {
		if fi, err := os.Stat(path + side); err != nil || fi.Size() == 0 {
			continue
		}
		tmp, err := os.MkdirTemp("", "foxsync-idb-")
		if err != nil {
			return nil, false
		}
		defer os.RemoveAll(tmp)
		open, q = filepath.Join(tmp, "db"), url.Values{}
		for _, s := range []string{"", "-wal", "-journal"} {
			if err := copyFile(path+s, open+s); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, false
			}
		}
		break
	}
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(open, q))
	if err != nil {
		return nil, false
	}
	defer db.Close()
	var version int
	if db.QueryRow(`PRAGMA user_version`).Scan(&version) != nil || (version>>4 < 25 || version>>4 > idbLayoutNew) {
		return nil, false
	}
	rows, err := db.Query(`SELECT CAST(id AS TEXT) FROM file`)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	ids = map[string]bool{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) != nil {
			return nil, false
		}
		ids[id] = true
	}
	return ids, rows.Err() == nil
}

// inspectIDB compares the database at path with its blob folder. ok is false when nothing can be said. A file of any
// size counts as there, and one Firefox has a note about (journals/) is one it is about to remove: both are healthy.
func inspectIDB(path string) (p IDBProblem, ok bool) {
	listed, ok := listedFiles(path)
	if !ok {
		return p, false
	}
	have := map[string]bool{}
	ents, err := os.ReadDir(filesDir(path))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return p, false
	}
	for _, de := range ents {
		n := de.Name()
		if !de.Type().IsRegular() || !isFileID(n) {
			continue
		}
		have[n] = true
		if _, err := os.Lstat(filepath.Join(filesDir(path), "journals", n)); !listed[n] && err != nil {
			p.Stray = append(p.Stray, n)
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

// InspectAddonData lists the add-on databases of a profile whose blob folder does not match them. It only reads. The
// browser must be closed: a running one changes both between two looks.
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
