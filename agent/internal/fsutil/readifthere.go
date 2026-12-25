package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"time"
)

// ReadIfThere reads a file that is about to be written again with changes: nil when there is none. Any other error is
// returned, after some tries, since on Windows another program can hold a file for a moment. Who takes that for "no
// file" writes a new one without all that was in it.
func ReadIfThere(path string) (b []byte, err error) {
	for wait := 20 * time.Millisecond; ; wait *= 2 {
		if b, err = os.ReadFile(path); err == nil {
			return b, nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if wait > 700*time.Millisecond {
			return nil, err
		}
		time.Sleep(wait)
	}
}
