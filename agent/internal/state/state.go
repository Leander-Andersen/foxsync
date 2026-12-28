// Package state owns the agent's on-disk state: config (XDG config dir) and secrets, per-layer
// base snapshot ids, pulled-head marks, cached policy and backups (XDG data dir, 0700/0600).
// All writes are atomic (temp file + rename).
package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"filippo.io/age"

	"foxsync/internal/crypt"
	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
)

type Mapping struct {
	Path        string `json:"path"`   // absolute local profile directory
	Family      string `json:"family"` // firefox | waterfox
	LogicalID   string `json:"logical_id"`
	LogicalName string `json:"logical_name"`
	// FirstTransfer is the intent for the first transfer of a profile that was linked to a synced profile that
	// already has data: "adopt" (replace the local files with the synced copy) or "merge" (keep both sides, conflicts
	// are recorded). The daemon runs it by itself once the browser is closed, then clears it. Empty = none pending.
	FirstTransfer string `json:"first_transfer,omitempty"`
	// BookmarksPending is set while the synced bookmarks could not be written into this profile (it has no
	// places.sqlite yet). While it is set, a push never derives bookmark changes or tombstones from the profile's
	// own places.sqlite: that database was not written by foxsync.
	BookmarksPending bool `json:"bookmarks_pending,omitempty"`
	// OtherHistory: add the history of the other Chrome-family browsers of the synced profile (design 115). Off unless
	// the person switched it on.
	OtherHistory bool `json:"other_history,omitempty"`
}

// First-transfer intents.
const (
	TransferAdopt = "adopt"
	TransferMerge = "merge"
)

type Config struct {
	Server              string              `json:"server"`
	DeviceID            string              `json:"device_id"`
	DeviceName          string              `json:"device_name"`
	ExtraRoots          []discover.Root     `json:"extra_roots,omitempty"`
	SyncIntervalMinutes int                 `json:"sync_interval_minutes,omitempty"`
	Mappings            []Mapping           `json:"mappings"`
	PlatformVersions    map[string]string   `json:"platform_versions,omitempty"`
	Browsers            map[string][]string `json:"browsers,omitempty"` // family -> command line
	// OwnedDirs are profile folders foxsync itself created or registered (new, copy, variant, re-register). Only
	// these are listed in the browser's profile list again by themselves when they drop out of it; any other
	// linked folder may have been removed on purpose (DESIGN section 27).
	OwnedDirs []string `json:"owned_dirs,omitempty"`
	// AccountID and AccountName are the account the linked profiles belong to. AccountCheck is set by a new approval
	// while profiles are linked: nothing syncs until the approving account was compared with it (DESIGN section 91).
	AccountID    string `json:"account_id,omitempty"`
	AccountName  string `json:"account_name,omitempty"`
	AccountCheck bool   `json:"account_check,omitempty"`
}

// MarkOwned records that foxsync made or registered the profile folder dir.
func (c *Config) MarkOwned(dir string) {
	dir = filepath.Clean(dir)
	if !c.Owns(dir) {
		c.OwnedDirs = append(c.OwnedDirs, dir)
	}
}

// Owns reports whether foxsync made or registered the profile folder dir.
func (c *Config) Owns(dir string) bool {
	dir = filepath.Clean(dir)
	for _, d := range c.OwnedDirs {
		if filepath.Clean(d) == dir {
			return true
		}
	}
	return false
}

// Key identifies the sync state (base, pulled, applied) of one LOCAL profile: two variants or two
// profiles linked to the same logical profile each have their own base per layer, exactly like two
// devices would. "<logical id>@<hash of the path>".
func (m Mapping) Key() string {
	h := sha256.Sum256([]byte(m.Path))
	return m.LogicalID + "@" + hex.EncodeToString(h[:4])
}

func (c *Config) Mapping(path string) *Mapping {
	for i := range c.Mappings {
		if c.Mappings[i].Path == path {
			return &c.Mappings[i]
		}
	}
	return nil
}

func (c *Config) SetMapping(m Mapping) {
	for i := range c.Mappings {
		if c.Mappings[i].Path == m.Path {
			c.Mappings[i] = m
			return
		}
	}
	c.Mappings = append(c.Mappings, m)
}

type State struct {
	Env       paths.Env
	manifests sync.Map // snapshot id -> its manifest (manifestof.go)
}

func Open() (*State, error) {
	env, err := paths.Resolve()
	if err != nil {
		return nil, err
	}
	discover.SetLockDir(env.DataDir) // cross-process lock files for profiles.ini and the group store
	return &State{Env: env}, nil
}

func (s *State) ensure() error {
	discover.SetLockDir(s.Env.DataDir)
	if err := fsutil.MkdirPrivate(s.Env.ConfigDir); err != nil {
		return err
	}
	if err := fsutil.MkdirPrivate(s.Env.DataDir); err != nil {
		return err
	}
	// secrets written by an older version, or by hand, with loose modes
	_ = fsutil.TightenFile(s.configPath())
	for _, n := range []string{"keyring.json", "device.key", "refresh_token", "master.key", "ui-session.json"} {
		_ = fsutil.TightenFile(s.dataPath(n))
	}
	return nil
}

func (s *State) configPath() string { return filepath.Join(s.Env.ConfigDir, "config.json") }
func (s *State) dataPath(n ...string) string {
	return filepath.Join(append([]string{s.Env.DataDir}, n...)...)
}

func (s *State) LoadConfig() (*Config, error) {
	b, err := os.ReadFile(s.configPath())
	if errors.Is(err, fs.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("config.json: %w", err)
	}
	return &c, nil
}

func (s *State) SaveConfig(c *Config) error {
	if err := s.ensure(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.configPath(), append(b, '\n'), 0o600)
}

// UpdateConfig is a read-modify-write of config.json under the inter-process config lock
// (config.lock in the data dir): the daemon, the CLI and the local GUI never drop each other's
// change. fn gets the freshly read config. Do not call it while already inside an UpdateConfig.
func (s *State) UpdateConfig(fn func(*Config) error) (*Config, error) {
	unlock, err := s.flock("config.lock", true)
	if err != nil {
		return nil, err
	}
	defer unlock()
	c, err := s.LoadConfig()
	if err != nil {
		return nil, err
	}
	if err := fn(c); err != nil {
		return c, err
	}
	return c, s.SaveConfig(c)
}

// ---- secrets ----

func (s *State) writeSecret(name string, data []byte) error {
	if err := s.ensure(); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.dataPath(name), data, 0o600)
}

func (s *State) SaveDeviceIdentity(id *age.X25519Identity) error {
	return s.writeSecret("device.key", []byte(id.String()+"\n"))
}

func (s *State) DeviceIdentity() (*age.X25519Identity, error) {
	b, err := os.ReadFile(s.dataPath("device.key"))
	if err != nil {
		return nil, err
	}
	return age.ParseX25519Identity(strings.TrimSpace(string(b)))
}

func (s *State) HasDeviceIdentity() bool {
	_, err := os.Stat(s.dataPath("device.key"))
	return err == nil
}

// ---- keyring ----

// The keyring holds every master key this device has, by key_id (DESIGN section 14). It lives in
// keyring.json (0600). Older agents kept one key in master.key without an id; it is adopted into the
// keyring under crypt.LegacyKeyID (the id the Worker migration gave the account's old single key) and the
// old file is renamed to master.key.migrated, never deleted.

type keyringFile struct {
	Keys []struct {
		KeyID string `json:"key_id"`
		Key   string `json:"key"` // crypt.EncodeRecovery form (bech32, no id)
	} `json:"keys"`
}

func (s *State) keyringPath() string { return s.dataPath("keyring.json") }

func (s *State) readKeyring() (map[string]crypt.MasterKey, error) {
	out := map[string]crypt.MasterKey{}
	b, err := os.ReadFile(s.keyringPath())
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var f keyringFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("keyring.json: %w", err)
	}
	for _, e := range f.Keys {
		mk, err := crypt.DecodeRecovery(e.Key)
		if err != nil {
			return nil, fmt.Errorf("keyring.json: key %s: %w", e.KeyID, err)
		}
		out[e.KeyID] = mk
	}
	return out, nil
}

func (s *State) writeKeyring(m map[string]crypt.MasterKey) error {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var f keyringFile
	for _, id := range ids {
		f.Keys = append(f.Keys, struct {
			KeyID string `json:"key_id"`
			Key   string `json:"key"`
		}{id, crypt.EncodeRecovery(m[id])})
	}
	b, _ := json.MarshalIndent(f, "", "  ")
	return s.writeSecret("keyring.json", append(b, '\n'))
}

// migrateLegacyKey adopts master.key into the keyring (caller holds keyring.lock).
func (s *State) migrateLegacyKey() error {
	old := s.dataPath("master.key")
	b, err := os.ReadFile(old)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	mk, err := crypt.DecodeRecovery(strings.TrimSpace(string(b)))
	if err != nil {
		return fmt.Errorf("master.key: %w", err)
	}
	ring, err := s.readKeyring()
	if err != nil {
		return err
	}
	if _, ok := ring[crypt.LegacyKeyID]; !ok {
		ring[crypt.LegacyKeyID] = mk
		if err := s.writeKeyring(ring); err != nil {
			return err
		}
	}
	return os.Rename(old, old+".migrated")
}

// Keyring returns every master key on this device, keyed by key_id.
func (s *State) Keyring() (map[string]crypt.MasterKey, error) {
	if _, err := os.Stat(s.dataPath("master.key")); err == nil {
		unlock, err := s.flock("keyring.lock", true)
		if err != nil {
			return nil, err
		}
		defer unlock()
		if err := s.migrateLegacyKey(); err != nil {
			return nil, err
		}
	}
	return s.readKeyring()
}

// AddKey stores a master key under its id. It reports whether the key was new. Adding an id that
// exists with different bytes is refused (a key id never changes its key).
func (s *State) AddKey(keyID string, mk crypt.MasterKey) (bool, error) {
	unlock, err := s.flock("keyring.lock", true)
	if err != nil {
		return false, err
	}
	defer unlock()
	if err := s.migrateLegacyKey(); err != nil {
		return false, err
	}
	ring, err := s.readKeyring()
	if err != nil {
		return false, err
	}
	if cur, ok := ring[keyID]; ok {
		if cur != mk {
			return false, fmt.Errorf("key %s is already stored with different content", keyID)
		}
		return false, nil
	}
	ring[keyID] = mk
	return true, s.writeKeyring(ring)
}

// KeyIDs lists the key ids this device holds, sorted. Unreadable state yields none.
func (s *State) KeyIDs() []string {
	ring, err := s.Keyring()
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(ring))
	for id := range ring {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// HasKeys reports whether this device holds at least one master key.
func (s *State) HasKeys() bool { return len(s.KeyIDs()) > 0 }

// RefreshStore implements api.RefreshStore on files in the data dir.
type RefreshStore struct{ s *State }

func (s *State) RefreshStore() *RefreshStore { return &RefreshStore{s} }

func (r *RefreshStore) Load() (string, error) {
	b, err := os.ReadFile(r.s.dataPath("refresh_token"))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func (r *RefreshStore) Save(token string) error {
	return r.s.writeSecret("refresh_token", []byte(token+"\n"))
}

func (r *RefreshStore) Lock() (func(), error) { return r.s.flock("refresh.lock", true) }

// HeldKeyIDs are the keys of this computer's keyring, by id only, newest first (see api.Client.Me). ok false: the
// keyring cannot be read, so nothing is known about it.
func (r *RefreshStore) HeldKeyIDs() (ids []string, ok bool) {
	ring, err := r.s.Keyring()
	if err != nil {
		return nil, false
	}
	for id := range ring {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return strings.Compare(b, a) })
	return ids, true
}

// RefreshStoreFor is RefreshStore for a client of one server: once this computer's login belongs to another address,
// that client can no longer read it, so a login is never sent to a server it was not made for.
func (s *State) RefreshStoreFor(server string) *BoundStore {
	return &BoundStore{RefreshStore{s}, server}
}

// BoundStore is a RefreshStore that only reads the login while it belongs to Server.
type BoundStore struct {
	RefreshStore
	Server string
}

func (r *BoundStore) Load() (string, error) {
	c, err := r.s.LoadConfig()
	if err != nil {
		return "", err
	}
	if c.Server != r.Server {
		return "", errors.New("this computer's login belongs to another server address now")
	}
	return r.RefreshStore.Load()
}

// Flock takes an exclusive advisory lock on a file in the data dir. When wait is false and the
// lock is held, it returns ErrLocked.
var ErrLocked = errors.New("locked by another foxsync process")

func (s *State) flock(name string, wait bool) (func(), error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(s.dataPath(name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := platform.LockFile(f, wait); err != nil {
		f.Close()
		if errors.Is(err, platform.ErrWouldBlock) {
			return nil, ErrLocked
		}
		return nil, err
	}
	return func() { platform.UnlockFile(f); f.Close() }, nil
}

// TryLock is used to keep two sync runs (or a daemon and a CLI) from racing.
func (s *State) TryLock(name string) (func(), error) { return s.flock(name, false) }

// InstanceWait is how long a program that may run only once waits for its lock.
const InstanceWait = 5 * time.Second

// InstanceLock takes the lock of a program that may run only once. Held once does not mean that another one runs:
// Windows frees the locks of a process a moment after it ended (up to 25 ms seen), and the tray, the GUI and the
// installer take daemon.lock for an instant to see whether it is free. A background sync that restarted itself after an
// update and gave up at the first try was gone (DESIGN section 71). stop (nil = never) ends the wait with ErrLocked.
func (s *State) InstanceLock(name string, wait time.Duration, stop func() bool) (func(), error) {
	for end := time.Now().Add(wait); ; time.Sleep(50 * time.Millisecond) {
		if stop != nil && stop() {
			return nil, ErrLocked
		}
		unlock, err := s.TryLock(name)
		if !errors.Is(err, ErrLocked) || !time.Now().Before(end) {
			return unlock, err
		}
	}
}

// ---- per (profile, layer) maps ----

type kv map[string]string

// legacyKey maps a "<id>@<hash>/<layer>" key to the phase-2 "<id>/<layer>" key.
func legacyKey(k string) string {
	if i := strings.IndexByte(k, '@'); i > 0 {
		if j := strings.IndexByte(k[i:], '/'); j > 0 {
			return k[:i] + k[i+j:]
		}
	}
	return k
}

// rebuilt are the maps that only save work or are shown: written without waiting for the disk, and one that a power cut
// damaged counts as empty and fills again.
var rebuilt = map[string]bool{"applied.json": true, "skipped.json": true, "times.json": true}

func (s *State) loadKV(name string) (kv, error) {
	b, err := os.ReadFile(s.dataPath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return kv{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := kv{}
	if err := json.Unmarshal(b, &m); err != nil {
		if rebuilt[name] {
			return kv{}, nil
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return m, nil
}

func (s *State) saveKV(name string, m kv) error {
	b, _ := json.MarshalIndent(m, "", "  ")
	if !rebuilt[name] {
		return s.writeSecret(name, append(b, '\n'))
	}
	if err := s.ensure(); err != nil {
		return err
	}
	return fsutil.WriteFileCache(s.dataPath(name), append(b, '\n'), 0o600)
}

// updateKV is a read-modify-write of one of the small json maps under a blocking lock, so two
// foxsync processes (daemon and CLI) setting different keys never drop each other's update. The
// file itself is replaced atomically (writeSecret).
func (s *State) updateKV(name string, fn func(kv)) error {
	unlock, err := s.flock("kv.lock", true)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := s.loadKV(name)
	if err != nil {
		return err
	}
	was := maps.Clone(m)
	fn(m)
	if maps.Equal(was, m) {
		return nil // nothing new: every write waits for the disk
	}
	return s.saveKV(name, m)
}

// LockProfile takes the inter-process lock of one linked profile (key = Mapping.Key()): the
// daemon, the CLI and the local GUI never push, pull or apply the same profile concurrently.
// It waits up to wait, calling onWait once when it has to; ErrLocked after that.
func (s *State) LockProfile(key string, wait time.Duration, onWait func()) (func(), error) {
	h := sha256.Sum256([]byte(key))
	name := "profile-" + hex.EncodeToString(h[:8]) + ".lock"
	deadline := time.Now().Add(wait)
	told := false
	for {
		unlock, err := s.flock(name, false)
		if err == nil {
			return unlock, nil
		}
		if !errors.Is(err, ErrLocked) || !time.Now().Before(deadline) {
			return nil, err
		}
		if !told && onWait != nil {
			told = true
			onWait()
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func key(pid, layer string) string { return pid + "/" + layer }

// Base returns the last snapshot this device synced for (profile, layer), or "".
func (s *State) Base(pid, layer string) (string, error) {
	m, err := s.loadKV("bases.json")
	v, ok := m[key(pid, layer)]
	if !ok {
		v = m[legacyKey(key(pid, layer))]
	}
	return v, err
}

func (s *State) SetBase(pid, layer, sid string) error {
	s.DropFolded(pid, layer) // a real base replaces whatever was folded against the old one (DESIGN section 55)
	return s.updateKV("bases.json", func(m kv) {
		m[key(pid, layer)] = sid
		s.setManifest(m, key(pid, layer), sid)
	})
}

// Pulled is the remote head snapshot that has been downloaded (not applied) for (profile, layer).
func (s *State) Pulled(pid, layer string) (string, error) {
	m, err := s.loadKV("pulled.json")
	v, ok := m[key(pid, layer)]
	if !ok {
		v = m[legacyKey(key(pid, layer))]
	}
	return v, err
}

func (s *State) SetPulled(pid, layer, sid string) error {
	return s.updateKV("pulled.json", func(m kv) { m[key(pid, layer)] = sid })
}

// Applied records which snapshot a layer was last materialised from and a SHA-256 of the local
// manifest taken right after (so edits made by the restore itself, such as bookmarks written into
// places.sqlite, are not mistaken for user changes later). Value: "<snapshot>:<sha256hex>".
func (s *State) Applied(pid, layer string) (sid, sum string, err error) {
	m, err := s.loadKV("applied.json")
	if err != nil {
		return "", "", err
	}
	v, ok := m[key(pid, layer)]
	if !ok {
		v = m[legacyKey(key(pid, layer))]
	}
	sid, sum, _ = strings.Cut(v, ":")
	return sid, sum, nil
}

func (s *State) SetApplied(pid, layer, sid, sum string) error {
	return s.updateKV("applied.json", func(m kv) { m[key(pid, layer)] = sid + ":" + sum })
}

// Skipped returns the warnings of files the last snapshot of (profile, layer) could not read ("skipped x:
// cannot be read (...)"); they were left out of that snapshot and their previous version kept.
func (s *State) Skipped(pid, layer string) []string {
	m, _ := s.loadKV("skipped.json")
	v := m[key(pid, layer)]
	if v == "" {
		return nil
	}
	return strings.Split(v, "\n")
}

// SetSkipped records the current warnings of (profile, layer); none clears the entry (the files read fine
// again). It returns the previous ones, so the caller can tell what is new and what recovered.
func (s *State) SetSkipped(pid, layer string, lines []string) (prev []string, err error) {
	err = s.updateKV("skipped.json", func(m kv) {
		if v := m[key(pid, layer)]; v != "" {
			prev = strings.Split(v, "\n")
		}
		if len(lines) == 0 {
			delete(m, key(pid, layer))
			return
		}
		m[key(pid, layer)] = strings.Join(lines, "\n")
	})
	return prev, err
}

// ---- directories ----

func (s *State) BlobCacheDir() string { return s.dataPath("pulled", "blobs") }
func (s *State) BackupDir() string    { return s.dataPath("backups") }
func (s *State) TmpDir() string       { return s.dataPath("tmp") }

// TrashDir is where "delete a local profile" moves the profile folder (nothing is ever removed outright).
func (s *State) TrashDir() string    { return s.dataPath("trash") }
func (s *State) PolicyCache() string { return s.dataPath("policy.json") }

func (s *State) MkdirData(p string) error { return fsutil.MkdirPrivate(p) }

// ---- cross-browser guard ----

// GuardEntry flags a linked profile directory that the other browser family last opened.
type GuardEntry struct {
	Path       string `json:"path"`
	Expected   string `json:"expected"`   // family the profile is linked as
	Seen       string `json:"seen"`       // family that last opened it
	Since      int64  `json:"since"`      // unix seconds the daemon noticed
	CompatSum  string `json:"compat_sum"` // hash of compatibility.ini at detection (a new run changes it)
	Restored   bool   `json:"restored"`   // native files were restored from the family layer
	RestoredAt int64  `json:"restored_at,omitempty"`
	Backup     string `json:"backup,omitempty"`
}

func (s *State) Guard() (map[string]GuardEntry, error) {
	b, err := os.ReadFile(s.dataPath("guard.json"))
	out := map[string]GuardEntry{}
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("guard.json: %w", err)
	}
	return out, nil
}

// SetGuard stores (or, with ok=false, removes) the guard entry of a profile path.
func (s *State) SetGuard(path string, e GuardEntry, ok bool) error {
	m, err := s.Guard()
	if err != nil {
		m = map[string]GuardEntry{}
	}
	if ok {
		m[path] = e
	} else {
		delete(m, path)
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	return s.writeSecret("guard.json", append(b, '\n'))
}

// ---- activity times (for the GUI and the variant report) ----

// Time returns a recorded unix-millisecond time, or 0. kind: "push" | "apply".
func (s *State) Time(kind, mappingKey string) int64 {
	m, err := s.loadKV("times.json")
	if err != nil {
		return 0
	}
	var n int64
	fmt.Sscan(m[kind+"/"+mappingKey], &n)
	return n
}

func (s *State) SetTime(kind, mappingKey string, ms int64) error {
	return s.updateKV("times.json", func(m kv) { m[kind+"/"+mappingKey] = fmt.Sprint(ms) })
}

// SetTimes records the same time under several "kind/key" names in one write.
func (s *State) SetTimes(ms int64, names ...string) error {
	return s.updateKV("times.json", func(m kv) {
		for _, n := range names {
			m[n] = fmt.Sprint(ms)
		}
	})
}

// ---- daemon log (content-free key=value lines) ----

func (s *State) DaemonLogPath() string { return s.dataPath("daemon.log") }

// DaemonLog opens the daemon's own log file for appending; an oversized file is cut down to its
// newest part first.
func (s *State) DaemonLog() (*os.File, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	p := s.DaemonLogPath()
	if fi, err := os.Stat(p); err == nil && fi.Size() > 1<<20 {
		if b, err := os.ReadFile(p); err == nil {
			b = b[len(b)-256<<10:]
			if i := strings.IndexByte(string(b), '\n'); i >= 0 {
				b = b[i+1:]
			}
			_ = fsutil.WriteFileAtomic(p, b, 0o600)
		}
	}
	return os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// TailLog returns the last n lines of the daemon log.
func (s *State) TailLog(n int) []string {
	b, err := os.ReadFile(s.DaemonLogPath())
	if err != nil {
		return nil
	}
	if len(b) > 256<<10 {
		b = b[len(b)-256<<10:]
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// ---- picker looks waiting to be written (section 45) ----

// PendingLook is the JSON of a look that could not be written into the browser's profile list yet (a browser of
// that profile folder ran); "" = nothing pending.
func (s *State) PendingLook(mappingKey string) string {
	m, _ := s.loadKV("looks.json")
	return m[mappingKey]
}

func (s *State) SetPendingLook(mappingKey, js string) error {
	return s.updateKV("looks.json", func(m kv) {
		if js == "" {
			delete(m, mappingKey)
		} else {
			m[mappingKey] = js
		}
	})
}
