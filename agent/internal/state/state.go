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
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"filippo.io/age"

	"foxsync/internal/crypt"
	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
)

type Mapping struct {
	Path        string `json:"path"`   // absolute local profile directory
	Family      string `json:"family"` // firefox | waterfox
	LogicalID   string `json:"logical_id"`
	LogicalName string `json:"logical_name"`
}

type Config struct {
	Server              string              `json:"server"`
	DeviceID            string              `json:"device_id"`
	DeviceName          string              `json:"device_name"`
	ExtraRoots          []discover.Root     `json:"extra_roots,omitempty"`
	SyncIntervalMinutes int                 `json:"sync_interval_minutes,omitempty"`
	Mappings            []Mapping           `json:"mappings"`
	PlatformVersions    map[string]string   `json:"platform_versions,omitempty"`
	Browsers            map[string][]string `json:"browsers,omitempty"` // family -> command line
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

type State struct{ Env paths.Env }

func Open() (*State, error) {
	env, err := paths.Resolve()
	if err != nil {
		return nil, err
	}
	return &State{Env: env}, nil
}

func (s *State) ensure() error {
	if err := fsutil.MkdirPrivate(s.Env.ConfigDir); err != nil {
		return err
	}
	return fsutil.MkdirPrivate(s.Env.DataDir)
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

func (s *State) SaveMasterKey(m crypt.MasterKey) error {
	return s.writeSecret("master.key", []byte(crypt.EncodeRecovery(m)+"\n"))
}

func (s *State) MasterKey() (crypt.MasterKey, error) {
	b, err := os.ReadFile(s.dataPath("master.key"))
	if err != nil {
		return crypt.MasterKey{}, err
	}
	return crypt.DecodeRecovery(strings.TrimSpace(string(b)))
}

func (s *State) HasMasterKey() bool {
	_, err := os.Stat(s.dataPath("master.key"))
	return err == nil
}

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
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		if err == syscall.EWOULDBLOCK {
			return nil, ErrLocked
		}
		return nil, err
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// TryLock is used to keep two sync runs (or a daemon and a CLI) from racing.
func (s *State) TryLock(name string) (func(), error) { return s.flock(name, false) }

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
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return m, nil
}

func (s *State) saveKV(name string, m kv) error {
	b, _ := json.MarshalIndent(m, "", "  ")
	return s.writeSecret(name, append(b, '\n'))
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
	m, err := s.loadKV("bases.json")
	if err != nil {
		return err
	}
	m[key(pid, layer)] = sid
	return s.saveKV("bases.json", m)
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
	m, err := s.loadKV("pulled.json")
	if err != nil {
		return err
	}
	m[key(pid, layer)] = sid
	return s.saveKV("pulled.json", m)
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
	m, err := s.loadKV("applied.json")
	if err != nil {
		return err
	}
	m[key(pid, layer)] = sid + ":" + sum
	return s.saveKV("applied.json", m)
}

// ---- directories ----

func (s *State) BlobCacheDir() string { return s.dataPath("pulled", "blobs") }
func (s *State) BackupDir() string    { return s.dataPath("backups") }
func (s *State) TmpDir() string       { return s.dataPath("tmp") }
func (s *State) PolicyCache() string  { return s.dataPath("policy.json") }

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
	m, err := s.loadKV("times.json")
	if err != nil {
		m = kv{}
	}
	m[kind+"/"+mappingKey] = fmt.Sprint(ms)
	return s.saveKV("times.json", m)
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
