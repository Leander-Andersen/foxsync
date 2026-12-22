package snapshot

import (
	"errors"
	"io/fs"
	"os"
	"time"

	"foxsync/internal/places"
	"foxsync/internal/platform"
)

func (o StageOpts) ended() error {
	if o.Ctx == nil {
		return nil
	}
	return o.Ctx.Err()
}

// backupFromCopy is places.Backup for a database that must not be opened where it is: it copies the database with its
// journal files next to dst and backs that copy up. held: with the browser running, the database is locked by it or
// kept changing, so no consistent copy could be had.
func backupFromCopy(src, dst string, live bool) (held bool, err error) {
	if live && platform.ExclusivelyLocked(src) {
		return true, nil
	}
	names := []string{"", "-wal", "-journal"}
	cp := dst + ".src"
	remove := func() {
		for _, n := range append(names, "-shm") {
			_ = os.Remove(cp + n)
		}
	}
	defer remove()
	sigs := func() (out [3]FileSig) {
		for i, n := range names {
			out[i], _ = sigOf2(src + n)
		}
		return out
	}
	for try := 0; try < 3; try++ {
		remove()
		before := sigs()
		for _, n := range names {
			if err := copyFile(src+n, cp+n); err != nil && (n == "" || !errors.Is(err, fs.ErrNotExist)) {
				return false, err
			}
		}
		if sigs() == before {
			return false, places.BackupOwn(cp, dst)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if live {
		return true, nil
	}
	return false, srcError{errors.New("the file kept changing while it was copied")}
}
