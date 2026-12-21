package doctor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/fsutil"
	"foxsync/internal/platform"
	"foxsync/internal/state"
)

// errBusy: another foxsync program holds the refresh lock right now.
var errBusy = errors.New("another foxsync program is refreshing the login right now")

// roStore is the refresh-token store of a doctor run. The question was how to check the login while the background sync
// runs, because the server's refresh tokens rotate: every exchange spends the stored token and returns a new one.
//
// Choice: doctor does exactly what every foxsync program does, no more and no less, and never in a way that could lose a
// token:
//   - the refresh lock (refresh.lock, the one the background sync takes for its own exchange) is taken without waiting
//     longer than a few seconds, and only around the exchange. The background sync waits for that lock rather than
//     skipping work, and it re-reads refresh_token from disk under the lock, so it always uses the newest token;
//   - the rotated token is written to disk (atomically, same file and mode) BEFORE it is used, by api.Client as always;
//   - when the lock is busy doctor does not wait for it or ask the server: the login check says it could not run;
//   - the access token a doctor run gets is its own and is never stored; a token the background sync holds stays valid
//     (the server keeps access tokens until they expire).
//
// Alternatives rejected: reading the background sync's access token (it is never stored), or skipping the login check
// while the background sync runs (that is when it matters). A token exchange is the one thing doctor writes: the file
// refresh_token (only when the server really rotated it; an unchanged token is not rewritten) and the server's token
// table. Nothing is created: a missing refresh.lock means no other foxsync ever ran here, so there is nobody to wait for.
type roStore struct {
	dir  string
	wait time.Duration
}

func (s *roStore) path() string { return filepath.Join(s.dir, "refresh_token") }

func (s *roStore) Load() (string, error) {
	b, err := os.ReadFile(s.path())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func (s *roStore) Save(token string) error {
	if cur, err := s.Load(); err == nil && cur == token {
		return nil // the server did not rotate it: leave the file (and its modification time) alone
	}
	return fsutil.WriteFileAtomic(s.path(), []byte(token+"\n"), 0o600)
}

func (s *roStore) Lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(s.dir, "refresh.lock"), os.O_RDWR, 0o600) // no O_CREATE: never creates
	if errors.Is(err, os.ErrNotExist) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(s.wait)
	for {
		err := platform.LockFile(f, false)
		if err == nil {
			return func() { platform.UnlockFile(f); f.Close() }, nil
		}
		if !errors.Is(err, platform.ErrWouldBlock) {
			f.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, errBusy
		}
		time.Sleep(100 * time.Millisecond)
	}
}

var _ api.RefreshStore = (*roStore)(nil)

func newStore(st *state.State, wait time.Duration) *roStore {
	return &roStore{dir: st.Env.DataDir, wait: wait}
}
