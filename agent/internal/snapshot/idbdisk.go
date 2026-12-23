package snapshot

import (
	"database/sql"
	"encoding/binary"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
)

// headerLayout is the IndexedDB layout in a database's file header, 0 when it cannot be read.
func headerLayout(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	var h [4]byte // user_version
	if _, err := f.ReadAt(h[:], 60); err != nil {
		return 0
	}
	return int(binary.BigEndian.Uint32(h[:]) >> 4)
}

// writesOlderIDB says whether the browser of the profile is one from before layout 27: the databases it keeps for itself
// (foxsync never writes those) are all in an older one. A newer browser brings each of them up when it opens it.
func writesOlderIDB(profileDir string) bool {
	own, _ := filepath.Glob(filepath.Join(profileDir, "storage", "permanent", "chrome", "idb", "*.sqlite"))
	older := false
	for _, p := range own {
		switch l := headerLayout(p); {
		case l >= idbLayoutNew:
			return false
		case l == idbLayoutOld:
			older = true
		}
	}
	return older
}

// olderOnDisk brings an add-on's database in a profile to the older form, for a browser that cannot open it as it is
// (DESIGN section 77). The browser must be closed. The work is done on copies; the database itself goes into place last,
// so a run that is cut off leaves one that is taken up again. A browser that was started meanwhile keeps its files: an
// updated one, whose own databases are still in the old layout, does open this one, and may be writing to it.
func olderOnDisk(profileDir, path string) (changed bool, err error) {
	if _, err := os.Stat(path + "-journal"); err == nil {
		return false, nil // a write that was cut off: the browser settles it first
	}
	if live, _ := discover.InUse(profileDir); live { // it may have come while another database was worked on
		return false, nil
	}
	if came, err := foldWAL(profileDir, path); err != nil || came {
		return false, err
	}
	tmp, err := os.MkdirTemp(profileDir, ".foxsync-tmp-") // RemoveLeftovers knows it
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	before, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	files := strings.TrimSuffix(path, ".sqlite") + ".files"
	values := map[string]string{} // copy -> the file it replaces
	var missed error
	db := filepath.Join(tmp, "db")
	if err := copyPlain(path, db); err != nil {
		return false, err
	}
	changed, _, err = OlderIDB(db, func(id string) string {
		p := filepath.Join(files, id)
		if v, ok := valueVersion(p); !ok || v != cloneVersion {
			return p // only read
		}
		c := filepath.Join(tmp, "v"+id)
		if err := copyPlain(p, c); err != nil {
			missed = err
			return ""
		}
		values[c] = p
		return c
	})
	if err == nil {
		err = missed
	}
	if err != nil || !changed {
		return false, err
	}
	values[db] = path
	for c, p := range values { // on the disk, and as old as what they replace: nothing was changed by anybody
		if err := settle(c, p); err != nil {
			return false, err
		}
	}
	delete(values, db)
	if repairReady != nil {
		repairReady()
	}
	for c, p := range values {
		if browserCame(profileDir, path, before) {
			return false, nil // the values that went already are read by every browser
		}
		if err := fsutil.Rename(c, p); err != nil {
			return false, err
		}
	}
	if browserCame(profileDir, path, before) {
		return false, nil
	}
	return true, fsutil.Rename(db, path)
}

// repairReady is for tests only; it runs when the copies are ready and nothing is replaced yet.
var repairReady func()

// browserCame says whether a browser uses the profile now, or touched the database since it was copied.
func browserCame(profileDir, path string, before os.FileInfo) bool {
	if live, _ := discover.InUse(profileDir); live {
		return true
	}
	for _, side := range []string{"-wal", "-journal"} {
		if _, err := os.Lstat(path + side); err == nil {
			return true
		}
	}
	now, err := os.Stat(path)
	return err != nil || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime())
}

// settle writes the copy through to the disk and gives it the times of the original.
func settle(c, original string) error {
	fi, err := os.Stat(original)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(c, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Chtimes(c, fi.ModTime(), fi.ModTime())
}

// foldWAL writes what waits in the database's log into the database and ends the log, so that the file can be replaced.
// came says that a browser was started meanwhile: the log is then the browser's, and taking it away would lose its saves.
func foldWAL(profileDir, path string) (came bool, err error) {
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
		saved := fi.ModTime() // the newest save is the log's
		db, err := sql.Open("sqlite", fsutil.SQLiteURI(path, url.Values{}))
		if err != nil {
			return false, err
		}
		db.SetMaxOpenConns(1)
		_, err = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		if cerr := db.Close(); err == nil {
			err = cerr
		}
		if live, _ := discover.InUse(profileDir); live {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
			return false, errors.New("its log could not be written back")
		}
		if err := os.Chtimes(path, saved, saved); err != nil {
			return false, err
		}
	}
	for _, side := range []string{"-wal", "-shm"} {
		if live, _ := discover.InUse(profileDir); live {
			return true, nil
		}
		if err := os.Remove(path + side); err != nil && !os.IsNotExist(err) {
			return false, err
		}
	}
	return false, nil
}

func copyPlain(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
