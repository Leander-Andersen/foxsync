package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// A synced folder that dropped out of the profile list is listed again by itself only when foxsync made it
// (Config.OwnedDirs); a foreign one is only reported.
func TestEnsureSwitcherReRegistersOnlyFoxsyncMadeFolders(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".mozilla", "firefox")
	mine := filepath.Join(root, "abcd1234.Mine")
	foreign := filepath.Join(root, "efgh5678.Foreign")
	for _, d := range []string{mine, foreign} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(d, "times.json"), []byte("{}"), 0o600)
	}
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte("[General]\nStartWithLastProfile=1\nVersion=2\n"), 0o644)
	st := &state.State{Env: paths.Env{Home: home, ConfigDir: filepath.Join(home, "cfg"), DataDir: filepath.Join(home, "data")}}
	const lid = "01HZZZZZZZZZZZZZZZZZZZZZZZ"
	e := &Engine{St: st, Cfg: &state.Config{
		Mappings:  []state.Mapping{{Path: mine, Family: "firefox", LogicalID: lid, LogicalName: "Mine"}, {Path: foreign, Family: "firefox", LogicalID: lid, LogicalName: "Foreign"}},
		OwnedDirs: []string{mine},
	}}
	if err := st.SaveConfig(e.Cfg); err != nil { // markOwned reloads the config from disk
		t.Fatal(err)
	}
	fixed, flagged, errs := e.EnsureSwitcher()
	if len(errs) != 0 || len(fixed) != 1 || fixed[0].Path != mine || !fixed[0].Registered || fixed[0].IniBackup == "" {
		t.Fatalf("fixed=%+v errs=%v", fixed, errs)
	}
	if len(flagged) != 1 || flagged[0].Path != foreign {
		t.Fatalf("flagged=%+v", flagged)
	}
	ib, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	if !strings.Contains(string(ib), "Path=abcd1234.Mine") || strings.Contains(string(ib), "Foreign") {
		t.Fatalf("ini:\n%s", ib)
	}
	if _, err := os.Stat(fixed[0].IniBackup); err != nil {
		t.Fatal("no ini backup:", err)
	}
	// second pass: mine is listed, the foreign one is still only flagged
	fixed, flagged, errs = e.EnsureSwitcher()
	if len(fixed) != 0 || len(errs) != 0 || len(flagged) != 1 {
		t.Fatalf("second pass: fixed=%v flagged=%v errs=%v", fixed, flagged, errs)
	}
}

// A pending key share keeps only the device id and the confirmed public key, and lapses after seven days.
func TestPendingShareExpires(t *testing.T) {
	home := t.TempDir()
	st := &state.State{Env: paths.Env{Home: home, ConfigDir: filepath.Join(home, "cfg"), DataDir: filepath.Join(home, "data")}}
	if err := os.MkdirAll(st.Env.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := st.AddPendingShare(state.PendingShare{DeviceID: "dev1", Pubkey: "age1x", CreatedAt: now.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if got := st.PendingShares(now); len(got) != 1 || got[0].Pubkey != "age1x" {
		t.Fatalf("pending: %+v", got)
	}
	if got := st.PendingShares(now.Add(state.PendingShareTTL + time.Minute)); len(got) != 0 {
		t.Fatalf("after 7 days: %+v", got)
	}
	if err := st.DropPendingShare("dev1", now); err != nil {
		t.Fatal(err)
	}
	if got := st.PendingShares(now); len(got) != 0 {
		t.Fatalf("after drop: %+v", got)
	}
}
