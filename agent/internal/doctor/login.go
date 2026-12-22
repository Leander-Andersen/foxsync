package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/fsutil"
	"foxsync/internal/platform"
	"foxsync/internal/state"
)

var (
	// errBusy: another foxsync program holds the refresh lock right now.
	errBusy = errors.New("another foxsync program is refreshing the login right now")
	// errNotWritable: a new token could not be saved, so the stored one is not spent.
	errNotWritable = errors.New("the data folder cannot be written")
	// errTokenNotSaved: the server rotated the token and the new one did not reach the disk.
	errTokenNotSaved = errors.New("the new login key could not be saved")
	// errExchangeLost: the exchange was sent and no complete answer came back.
	errExchangeLost = errors.New("the answer to the sign-in was lost")
)

// The server honours a spent token exactly once, within 60 s of the exchange that spent it, and revokes the device after
// that. So one retry, sent early enough to arrive inside that window, and never another.
const (
	exchangeAttempt = 20 * time.Second
	retryWithin     = 35 * time.Second // after the first attempt was started
	// retryPause lets the server finish the first request: a retry that overtakes it is taken for a replayed token
	retryPause = 4 * time.Second
)

// exchangeOnce is the transport of doctor's client. Only POST /api/token is treated differently: a lost answer is
// asked for again after a short pause (not after a timeout), and after that the token is never sent again in this run.
type exchangeOnce struct {
	base    http.RoundTripper
	attempt time.Duration
	pause   time.Duration // before the retry
	within  time.Duration // 0 = retryWithin
	lost    bool
}

func (x *exchangeOnce) RoundTrip(req *http.Request) (*http.Response, error) {
	base := x.base
	if base == nil {
		base = http.DefaultTransport
	}
	if req.Method != http.MethodPost || req.URL.Path != "/api/token" || req.GetBody == nil {
		return base.RoundTrip(req)
	}
	if x.lost {
		return nil, errExchangeLost
	}
	start := time.Now()
	resp, sent, err := x.try(base, req)
	if err == nil {
		return resp, nil
	}
	if sent && timedOut(err) {
		// the first request may still be on its way: arriving after a second one it would take back that one's token
		x.lost = true
		return nil, fmt.Errorf("%w (%v)", errExchangeLost, err)
	}
	pause, within := x.pause, x.within
	if within <= 0 {
		within = retryWithin
	}
	if !sent {
		pause = 0 // nothing to overtake
	} else if pause <= 0 {
		pause = retryPause
	}
	if time.Since(start)+pause < within && sleepCtx(req.Context(), pause) {
		resp2, sent2, err2 := x.try(base, req)
		if err2 == nil {
			return resp2, nil
		}
		sent, err = sent || sent2, err2
	}
	if !sent {
		return nil, err // nothing left this computer: the token is not spent
	}
	x.lost = true
	return nil, fmt.Errorf("%w (%v)", errExchangeLost, err)
}

func timedOut(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout()
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// try sends the exchange once and reads the whole answer. sent: the request was written to a connection.
func (x *exchangeOnce) try(base http.RoundTripper, req *http.Request) (*http.Response, bool, error) {
	limit := x.attempt
	if limit <= 0 {
		limit = exchangeAttempt
	}
	ctx, cancel := context.WithTimeout(req.Context(), limit)
	defer cancel()
	sent := false
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { sent = true }})
	body, err := req.GetBody()
	if err != nil {
		return nil, false, err
	}
	clone := req.Clone(ctx)
	clone.Body = body
	resp, err := base.RoundTrip(clone)
	if err != nil {
		return nil, sent, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16+1))
	if err != nil {
		return nil, true, err
	}
	if resp.StatusCode == http.StatusOK && !json.Valid(b) {
		return nil, true, errors.New("incomplete answer")
	}
	if resp.StatusCode >= 500 {
		// an intermediary may have lost the server's answer, so the token may already be spent
		return nil, true, fmt.Errorf("the server answered %d", resp.StatusCode)
	}
	resp.Body = io.NopCloser(bytes.NewReader(b))
	return resp, true, nil
}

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
//   - before the token is spent the data folder is proven writable, a lost answer is asked for once more (exchangeOnce),
//     and a save that fails is retried;
//   - the access token a doctor run gets is its own and is never stored; a token the background sync holds stays valid
//     (the server keeps access tokens until they expire).
//
// Alternatives rejected: reading the background sync's access token (it is never stored), or skipping the login check
// while the background sync runs (that is when it matters). A token exchange is the one thing doctor writes: the file
// refresh_token (only when the server really rotated it; an unchanged token is not rewritten) and the server's token
// table. Nothing is created: a missing refresh.lock means no other foxsync ever ran here, so there is nobody to wait for.
type roStore struct {
	dir   string
	wait  time.Duration // for the refresh lock
	retry time.Duration // how long a failing save is retried
	spent bool          // the server rotated the stored token and the new one was not saved: never send it again
}

func (s *roStore) path() string { return filepath.Join(s.dir, "refresh_token") }

func (s *roStore) read() (string, error) {
	b, err := os.ReadFile(s.path())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// Load is called right before the exchange: it is the last moment at which not spending the token is possible.
func (s *roStore) Load() (string, error) {
	if s.spent {
		return "", errTokenNotSaved
	}
	if err := provenWritable(s.dir); err != nil {
		return "", fmt.Errorf("%w: %v", errNotWritable, err)
	}
	return s.read()
}

var syncFile = (*os.File).Sync // replaced in tests

// provenWritable writes, syncs and removes a temporary file in dir.
func provenWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".doctor-write-test-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(make([]byte, 4096))
	if err == nil {
		err = syncFile(f)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func (s *roStore) Save(token string) error {
	if cur, err := s.read(); err == nil && cur == token {
		return nil // the server did not rotate it: leave the file (and its modification time) alone
	}
	deadline := time.Now().Add(s.retry)
	for {
		err := fsutil.WriteFileAtomic(s.path(), []byte(token+"\n"), 0o600)
		if err == nil {
			return nil
		}
		if !time.Now().Before(deadline) {
			s.spent = true
			return fmt.Errorf("%w: %v", errTokenNotSaved, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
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

func newStore(st *state.State, wait, retry time.Duration) *roStore {
	return &roStore{dir: st.Env.DataDir, wait: wait, retry: retry}
}
