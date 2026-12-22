package engine

import (
	"path/filepath"
	"testing"

	"foxsync/internal/api"
	"foxsync/internal/paths"
	"foxsync/internal/state"
)

func TestCollectBases(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st := &state.State{Env: paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	const pid = "01HZZZZZZZZZZZZZZZZZZZZZZZ"
	const s1, s2, s3 = "01HZZZZZZZZZZZZZZZZZZZZZZ1", "01HZZZZZZZZZZZZZZZZZZZZZZ2", "01HZZZZZZZZZZZZZZZZZZZZZZ3"
	work := state.Mapping{Path: filepath.Join(dir, "work"), Family: "firefox", LogicalID: pid, LogicalName: "Work"}
	shop := state.Mapping{Path: filepath.Join(dir, "shop"), Family: "waterfox", LogicalID: pid, LogicalName: "Work"}
	unlinked := state.Mapping{Path: filepath.Join(dir, "x"), Family: "firefox", LogicalID: "not-an-id"}
	cfg := &state.Config{Mappings: []state.Mapping{work, shop, unlinked}}
	e := &Engine{St: st, Cfg: cfg, ks: newKeyState()}

	if got := e.CollectBases(); len(got) != 0 {
		t.Fatalf("no bases yet: %v", got)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.SetBase(work.Key(), "common", s1))
	must(st.SetBase(shop.Key(), "common", s1)) // the same base twice counts once
	must(st.SetBase(work.Key(), "firefox", s2))
	must(st.SetBase(shop.Key(), "waterfox", s3))
	must(st.SetBase(unlinked.Key(), "common", s1)) // not a server profile
	got := e.CollectBases()
	want := []api.BaseReport{
		{ProfileID: pid, Layer: "common", SnapshotID: s1},
		{ProfileID: pid, Layer: "firefox", SnapshotID: s2},
		{ProfileID: pid, Layer: "waterfox", SnapshotID: s3},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}
