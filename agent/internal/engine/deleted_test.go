package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// A mapping whose logical profile was deleted on the server must be reported, not abort the command,
// and must be removable with Unlink.
func TestDeletedLogicalProfile(t *testing.T) {
	dir := t.TempDir()
	st := &state.State{Env: paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	prof := filepath.Join(dir, "p1")
	cfg := &state.Config{Server: "http://127.0.0.1:1", DeviceID: "d", Mappings: []state.Mapping{{Path: prof, Family: "firefox", LogicalID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", LogicalName: "gone"}}}
	ks := newKeyState()
	ks.listedAt = time.Now() // list is fresh: no server round trip, the id is simply unknown
	e := &Engine{St: st, Cfg: cfg, ks: ks}

	err := e.CheckKey(context.Background(), cfg.Mappings[0].LogicalID)
	if _, ok := IsDeleted(err); !ok {
		t.Fatalf("want DeletedError, got %v", err)
	}
	ps, err := e.StatusProfile(context.Background(), cfg.Mappings[0], false)
	if err != nil || !ps.Deleted {
		t.Fatalf("status: %+v %v", ps, err)
	}
	if _, err := e.Unlink("nonexistent"); err == nil {
		t.Fatal("unlink of an unlinked profile must fail")
	}
	m, err := e.Unlink(prof) // directory does not exist: matched by stored path
	if err != nil || m.LogicalName != "gone" || len(e.Cfg.Mappings) != 0 {
		t.Fatalf("unlink: %v %+v", err, e.Cfg.Mappings)
	}
	re, _ := st.LoadConfig()
	if len(re.Mappings) != 0 {
		t.Fatal("unlink not persisted")
	}
}
