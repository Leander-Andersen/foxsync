// Package state owns the agent's on-disk state: config (XDG config dir) and secrets, per-layer
// base snapshot ids, pulled-head marks, cached policy and backups (XDG data dir, 0700/0600).
// All writes are atomic (temp file + rename).
package state

import (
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
	Server              string          `json:"server"`
	DeviceID            string          `json:"device_id"`
	DeviceName          string          `json:"device_name"`
	ExtraRoots          []discover.Root `json:"extra_roots,omitempty"`
	SyncIntervalMinutes int             `json:"sync_interval_minutes,omitempty"`
	Mappings            []Mapping       `json:"mappings"`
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
	return m[key(pid, layer)], err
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
	return m[key(pid, layer)], err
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
	sid, sum, _ = strings.Cut(m[key(pid, layer)], ":")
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
