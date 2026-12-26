package state

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/paths"
)

func testState(t *testing.T) *State {
	d := t.TempDir()
	return &State{Env: paths.Env{Home: d, ConfigDir: filepath.Join(d, "cfg"), DataDir: filepath.Join(d, "data")}}
}

func TestLegacyMasterKeyMigratesToKeyring(t *testing.T) {
	s := testState(t)
	if err := os.MkdirAll(s.Env.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mk, _ := crypt.NewMasterKey()
	if err := os.WriteFile(filepath.Join(s.Env.DataDir, "master.key"), []byte(crypt.EncodeRecovery(mk)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !s.HasKeys() {
		t.Fatal("legacy key not seen")
	}
	ring, err := s.Keyring()
	if err != nil || ring[crypt.LegacyKeyID] != mk || len(ring) != 1 {
		t.Fatalf("ring %v %v", ring, err)
	}
	if _, err := os.Stat(filepath.Join(s.Env.DataDir, "master.key")); err == nil {
		t.Fatal("old file should have been renamed")
	}
	if _, err := os.Stat(filepath.Join(s.Env.DataDir, "master.key.migrated")); err != nil {
		t.Fatal("old file must be kept as .migrated")
	}
	// adding more keys keeps the migrated one; same id + different bytes is refused
	other, _ := crypt.NewMasterKey()
	id, _ := crypt.NewKeyID()
	if isNew, err := s.AddKey(id, other); err != nil || !isNew {
		t.Fatal(isNew, err)
	}
	if isNew, err := s.AddKey(id, other); err != nil || isNew {
		t.Fatal("re-adding must be a no-op", isNew, err)
	}
	if _, err := s.AddKey(id, mk); err == nil || !strings.Contains(err.Error(), "different") {
		t.Fatalf("conflicting key accepted: %v", err)
	}
	if got := s.KeyIDs(); len(got) != 2 {
		t.Fatal(got)
	}
	fi, _ := os.Stat(filepath.Join(s.Env.DataDir, "keyring.json"))
	if fi.Mode().Perm() != 0o600 && runtime.GOOS != "windows" { // Windows has no mode bits; the user profile ACL protects the file
		t.Fatalf("keyring mode %v", fi.Mode())
	}
}
