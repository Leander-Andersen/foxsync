package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func readLS(t *testing.T, root string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "Local State"))
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestReserveChromiumProfileMovesTheBrowsersCounter(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ls := `{"os_crypt":{"encrypted_key":"K"},"profile":{"info_cache":{"Default":{"name":"Work"},"Profile 3":{"name":"Gone"}},"profiles_created":4,"profiles_order":["Default","Profile 3"]}}`
	if err := os.WriteFile(filepath.Join(root, "Local State"), []byte(ls), 0o600); err != nil {
		t.Fatal(err)
	}
	// a folder the counter does not know about, in the way
	if err := os.MkdirAll(filepath.Join(root, "Profile 4"), 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := reserveChromiumProfile(root, "Shop")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dir) != "Profile 5" {
		t.Fatalf("started at the counter and moved past the folder in the way: %s", dir)
	}
	d := readLS(t, root)
	prof := d["profile"].(map[string]any)
	if prof["profiles_created"].(float64) != 6 {
		t.Fatalf("the counter must move past the new folder in the same write: %v", prof["profiles_created"])
	}
	if prof["info_cache"].(map[string]any)["Profile 5"].(map[string]any)["name"] != "Shop" {
		t.Fatal("not listed")
	}
	if got := prof["profiles_order"].([]any); len(got) != 3 || got[2] != "Profile 5" {
		t.Fatalf("order: %v", got)
	}
	if d["os_crypt"].(map[string]any)["encrypted_key"] != "K" {
		t.Fatal("another key was lost")
	}
	// a second one: the counter, not a rescan of the folders, names it
	dir2, err := reserveChromiumProfile(root, "Third")
	if err != nil || filepath.Base(dir2) != "Profile 6" {
		t.Fatalf("%s %v", dir2, err)
	}
	// timestamped backups, none overwritten
	m, _ := filepath.Glob(filepath.Join(root, "Local State.foxsync-bak-*"))
	if len(m) != 2 {
		t.Fatalf("backups: %v", m)
	}
}

func TestReserveChromiumProfileWithoutACounter(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "Local State"), []byte(`{"profile":{"info_cache":{"Default":{"name":"A"}}}}`), 0o600)
	os.MkdirAll(filepath.Join(root, "Profile 1"), 0o700)
	dir, err := reserveChromiumProfile(root, "B")
	if err != nil || filepath.Base(dir) != "Profile 2" {
		t.Fatalf("%s %v", dir, err)
	}
	if readLS(t, root)["profile"].(map[string]any)["profiles_created"].(float64) != 3 {
		t.Fatal("counter")
	}
}
