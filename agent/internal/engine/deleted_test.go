package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// A mapping whose logical profile was deleted on the server is reported (not an abort), unlinked on the spot,
// and recorded as a notice; the local profile folder stays untouched.
func TestDeletedLogicalProfile(t *testing.T) {
	dir := t.TempDir()
	st := &state.State{Env: paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	prof := filepath.Join(dir, "p1")
	if err := os.MkdirAll(prof, 0o700); err != nil {
		t.Fatal(err)
	}
	m := state.Mapping{Path: prof, Family: "firefox", LogicalID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", LogicalName: "gone"}
	cfg := &state.Config{Server: "http://127.0.0.1:1", DeviceID: "d", Mappings: []state.Mapping{m}}
	ks := newKeyState()
	ks.listedAt = time.Now() // list is fresh: no server round trip, the id is simply unknown
	e := &Engine{St: st, Cfg: cfg, ks: ks}

	err := e.CheckKey(context.Background(), m.LogicalID)
	if _, ok := IsDeleted(err); !ok {
		t.Fatalf("want DeletedError, got %v", err)
	}
	if len(e.Cfg.Mappings) != 0 {
		t.Fatalf("the mapping must be unlinked: %+v", e.Cfg.Mappings)
	}
	re, _ := st.LoadConfig()
	if len(re.Mappings) != 0 {
		t.Fatal("unlink not persisted")
	}
	if _, err := os.Stat(prof); err != nil {
		t.Fatal("the local profile folder must be untouched")
	}
	ns := st.Notices()
	if len(ns) != 1 || ns[0].LogicalName != "gone" || ns[0].Path != prof || ns[0].Family != "firefox" {
		t.Fatalf("notice: %+v", ns)
	}
	// noticing again (another command) does not duplicate it
	_ = e.CheckKey(context.Background(), m.LogicalID)
	if len(st.Notices()) != 1 {
		t.Fatal("duplicate notice")
	}
	ps, err := e.StatusProfile(context.Background(), m, false)
	if err != nil || !ps.Deleted {
		t.Fatalf("status: %+v %v", ps, err)
	}
	if _, err := e.Unlink("nonexistent"); err == nil {
		t.Fatal("unlink of an unlinked profile must fail")
	}
	// "Keep as a normal profile" closes the notice
	if err := e.DismissNotice(ns[0].ID); err != nil || len(st.Notices()) != 0 {
		t.Fatalf("dismiss: %v %+v", err, st.Notices())
	}
	if err := e.DismissNotice(ns[0].ID); err == nil {
		t.Fatal("dismissing twice must fail")
	}
}
