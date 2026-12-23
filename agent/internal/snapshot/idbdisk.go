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
// so a run that is cut off leaves one that is taken up again.
func olderOnDisk(profileDir, path string) (changed bool, err error) {
	if err := foldWAL(path); err != nil {
		return false, err
	}
	tmp, err := os.MkdirTemp(profileDir, ".foxsync-tmp-") // RemoveLeftovers knows it
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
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
	for c, p := range values {
		if err := fsutil.Rename(c, p); err != nil {
			return false, err
		}
	}
	return true, fsutil.Rename(db, path)
}

// foldWAL writes what waits in the database's log into the database and ends the log, so that the file can be replaced.
func foldWAL(path string) error {
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
		db, err := sql.Open("sqlite", fsutil.SQLiteURI(path, url.Values{}))
		if err != nil {
			return err
		}
		db.SetMaxOpenConns(1)
		_, err = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		if cerr := db.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
			return errors.New("its log could not be written back")
		}
	}
	for _, side := range []string{"-wal", "-shm"} {
		if err := os.Remove(path + side); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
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
