package snapshot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"foxsync/internal/fsutil"
)

// AddonRepair is what RepairAddonData did.
type AddonRepair struct {
	Moved, Restored int
	SavedIn         string // where the moved files are
	// Lost are the databases with files that are gone and that no backup is proven to hold.
	Lost     []IDBProblem
	Warnings []string
}

// RepairAddonData makes add-ons able to save again (DESIGN section 70). The browser must be closed. A blob file its
// database does not list is moved below saveDir (this computer only, readable by this user only; never deleted). A
// listed file that is gone is put back only from a backup (tar.gz of the profile) that is proven to hold that very file.
func RepairAddonData(profileDir, saveDir string, backups []string) (r AddonRepair) {
	warn := func(format string, a ...any) { r.Warnings = append(r.Warnings, fmt.Sprintf(format, a...)) }
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	for _, p := range InspectAddonData(profileDir) {
		db := filepath.Join(profileDir, filepath.FromSlash(p.DB))
		for _, n := range p.Stray {
			dst := filepath.Join(saveDir, stamp, filepath.FromSlash(filesDir(p.DB)), n)
			if err := moveFile(filepath.Join(filesDir(db), n), dst); err != nil {
				warn("an add-on's data could not be repaired: %s", oneLineReason(err))
				continue
			}
			r.Moved, r.SavedIn = r.Moved+1, filepath.Join(saveDir, stamp)
		}
		if len(p.Missing) == 0 {
			continue
		}
		var left []string
		for _, n := range p.Missing {
			b, mt, ok := provenInBackups(db, p.DB, n, backups)
			if !ok {
				left = append(left, n)
				continue
			}
			dst := filepath.Join(filesDir(db), n)
			err := os.MkdirAll(filesDir(db), 0o700)
			if err == nil {
				err = fsutil.WriteFileAtomic(dst, b, 0o600)
			}
			if err != nil {
				warn("an add-on's file could not be put back: %s", oneLineReason(err))
				left = append(left, n)
				continue
			}
			_ = os.Chtimes(dst, mt, mt)
			r.Restored++
		}
		if len(left) > 0 {
			p.Missing = left
			r.Lost = append(r.Lost, p)
		}
	}
	return r
}

// moveFile moves src to dst, private to this user.
func moveFile(src, dst string) error {
	if err := fsutil.MkdirPrivate(filepath.Dir(dst)); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil { // another file system
		if err := copyFile(src, dst); err != nil {
			return err
		}
		if err := os.Remove(src); err != nil {
			return err
		}
	}
	return os.Chmod(dst, 0o600)
}

// rowsDigest identifies everything a database holds except its bookkeeping. pointed says that the value of a record is
// stored wholly in file id: then the rows say nothing about what is in that file.
func rowsDigest(db *sql.DB, id string) (digest [32]byte, pointed, ok bool) {
	h := sha256.New()
	for _, q := range []string{
		`SELECT name, version FROM database`,
		`SELECT * FROM object_store ORDER BY id`,
		`SELECT * FROM object_store_index ORDER BY id`,
		`SELECT object_store_id, key, index_data_values, file_ids, typeof(data), data FROM object_data ORDER BY object_store_id, key`,
		`SELECT id, refcount FROM file ORDER BY id`,
	} {
		rows, err := db.Query(q)
		if err != nil {
			return digest, false, false
		}
		cols, _ := rows.Columns()
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if rows.Scan(ptrs...) != nil {
				rows.Close()
				return digest, false, false
			}
			fmt.Fprintf(h, "%#v\n", vals)
			if len(cols) == 6 && fmt.Sprint(vals[4]) == "integer" {
				for _, t := range strings.Fields(fmt.Sprintf("%s", vals[3])) {
					pointed = pointed || strings.TrimLeft(t, `.-\/`) == id
				}
			}
		}
		if rows.Close(); rows.Err() != nil {
			return digest, false, false
		}
		h.Write([]byte{0})
	}
	h.Sum(digest[:0])
	return digest, pointed, true
}

func digestOf(path, id string) ([32]byte, bool) {
	db, done, ok := openIDB(path)
	if !ok {
		return [32]byte{}, false
	}
	defer done()
	d, pointed, ok := rowsDigest(db, id)
	return d, ok && !pointed
}

// provenInBackups returns the content of blob file id of the database at dbPath (rel in the backups). Proven means: a
// backup holds the same database row for row, with a blob folder that matches it, the record that uses the file is stored
// in the database itself, and every such backup agrees on the bytes.
func provenInBackups(dbPath, rel, id string, backups []string) (content []byte, mtime time.Time, ok bool) {
	want, good := digestOf(dbPath, id)
	if !good {
		return nil, mtime, false
	}
	for _, b := range backups {
		dir, times, err := extractUnit(b, rel)
		if err != nil {
			continue
		}
		copyDB := filepath.Join(dir, "db.sqlite")
		p, inspected := inspectIDB(copyDB)
		got, good := digestOf(copyDB, id)
		var data []byte
		if inspected && good && got == want && len(p.Stray) == 0 && !slices.Contains(p.Missing, id) {
			data, err = os.ReadFile(filepath.Join(filesDir(copyDB), id))
		}
		_ = os.RemoveAll(dir)
		if data == nil || err != nil {
			continue
		}
		if content != nil && !bytes.Equal(content, data) {
			return nil, mtime, false // two answers: neither is proven
		}
		content, mtime = data, times[id]
	}
	return content, mtime, content != nil
}

// extractUnit writes the database rel of a backup and its blob files into a private temporary folder, as db.sqlite and
// db.files/. The names written are fixed or numbers: nothing from the archive is used as a path.
func extractUnit(archive, rel string) (dir string, times map[string]time.Time, err error) {
	f, err := os.Open(archive)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", nil, err
	}
	if dir, err = os.MkdirTemp("", "foxsync-idb-"); err != nil {
		return "", nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	if err = os.Mkdir(filepath.Join(dir, "db.files"), 0o700); err != nil {
		return "", nil, err
	}
	times = map[string]time.Time{}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return dir, times, nil
		}
		if err != nil {
			return dir, nil, err
		}
		name := ""
		switch {
		case hdr.Name == rel, hdr.Name == rel+"-wal", hdr.Name == rel+"-journal":
			name = "db.sqlite" + strings.TrimPrefix(hdr.Name, rel)
		case path.Dir(hdr.Name) == filesDir(rel) && isFileID(path.Base(hdr.Name)):
			name = "db.files/" + path.Base(hdr.Name)
			times[path.Base(hdr.Name)] = hdr.ModTime
		default:
			continue
		}
		out, err := os.OpenFile(filepath.Join(dir, filepath.FromSlash(name)), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return dir, nil, err
		}
		_, err = io.Copy(out, tr)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return dir, nil, err
		}
	}
}
