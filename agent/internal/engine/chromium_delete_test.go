package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// chromeRoot is a Chrome user-data directory with Default and "Profile 1" (Shop).
func chromeRoot(t *testing.T) (*Engine, string, string) {
	t.Helper()
	home := t.TempDir()
	root := filepath.Join(home, ".config", "google-chrome")
	for _, d := range []string{"Default", "Profile 1"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(root, d, "Preferences"), []byte("{}"), 0o600)
	}
	os.WriteFile(filepath.Join(root, "Local State"), []byte(`{"os_crypt":{"k":"v"},"profile":{"info_cache":{"Default":{"name":"Work"},"Profile 1":{"name":"Shop","x":13400000000000001}},"last_active_profiles":["Default","Profile 1"],"last_used":"Profile 1","profiles_created":2,"profiles_order":["Default","Profile 1"]}}`), 0o600)
	st := &state.State{Env: paths.Env{Home: home, ConfigDir: filepath.Join(home, "cfg"), DataDir: filepath.Join(home, "data")}}
	e := &Engine{St: st, Cfg: &state.Config{}}
	if err := st.SaveConfig(e.Cfg); err != nil {
		t.Fatal(err)
	}
	return e, root, filepath.Join(root, "Profile 1")
}

func localState(t *testing.T, root string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "Local State"))
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestChromiumDeleteAndRestore(t *testing.T) {
	e, root, shop := chromeRoot(t)
	res, err := e.DeleteLocalProfile(shop, "Shop", true)
	if err != nil {
		t.Fatal(err)
	}
	ls := localState(t, root)
	if strings.Contains(ls, "Profile 1") || !strings.Contains(ls, `"last_used":"Default"`) || !strings.Contains(ls, `"os_crypt"`) {
		t.Fatalf("Local State: %s", ls)
	}
	if b, _ := os.ReadFile(res.IniBackup); !strings.Contains(string(b), "Profile 1") {
		t.Fatal("no copy of the old Local State")
	}
	if dirExists(shop) || !dirExists(res.Trash) {
		t.Fatal("the folder is not in the trash")
	}
	list, err := e.ListTrash()
	if err != nil || len(list) != 1 || list[0].Name != "Shop" {
		t.Fatalf("trash: %+v %v", list, err)
	}
	back, err := e.RestoreTrash(t.Context(), list[0].Entry)
	if err != nil || back.Path != shop || back.Name != "Shop" {
		t.Fatalf("restore: %+v %v", back, err)
	}
	ls = localState(t, root)
	if !dirExists(shop) || !strings.Contains(ls, `"name":"Shop","x":13400000000000001`) || !strings.Contains(ls, `"profiles_order":["Default","Profile 1"]`) {
		t.Fatalf("Local State after restore: %s", ls)
	}
}

func TestChromiumDeleteRefused(t *testing.T) {
	e, root, shop := chromeRoot(t)
	if _, err := e.DeleteLocalProfile(filepath.Join(root, "Default"), "", false); err == nil || !strings.Contains(err.Error(), "Default profile cannot be deleted. Stop syncing") {
		t.Fatalf("Default: %v", err)
	}
	for _, bad := range []string{`{"profile":{"info_cache":[]}}`, `not json`, `{"profile":{"info_cache":{},"last_used":7}}`} {
		os.WriteFile(filepath.Join(root, "Local State"), []byte(bad), 0o600)
		if _, err := e.DeleteLocalProfile(shop, "", false); err == nil || !strings.Contains(err.Error(), "does not know the form") {
			t.Fatalf("%s: %v", bad, err)
		}
		if b, _ := os.ReadFile(filepath.Join(root, "Local State")); string(b) != bad || !dirExists(shop) {
			t.Fatalf("%s: something changed", bad)
		}
	}
	// the only profile left
	os.RemoveAll(filepath.Join(root, "Default"))
	os.WriteFile(filepath.Join(root, "Local State"), []byte(`{"profile":{"info_cache":{"Profile 1":{"name":"Shop"}}}}`), 0o600)
	if _, err := e.DeleteLocalProfile(shop, "", false); err == nil || !strings.Contains(err.Error(), "only profile") {
		t.Fatalf("only: %v", err)
	}
}

func TestChromiumDeleteCutOff(t *testing.T) {
	for _, moved := range []bool{true, false} {
		e, root, shop := chromeRoot(t)
		os.MkdirAll(e.St.TrashDir(), 0o700)
		dest := filepath.Join(e.St.TrashDir(), "20260101-000000-chrome-Profile 1")
		writeTrashMeta(dest, trashMeta{Name: "Shop", Family: "chrome", Root: root, Dir: "Profile 1", Chromium: &chromiumTrash{Entry: []byte(`{"name":"Shop"}`), Pending: "delete"}})
		if moved {
			if err := os.Rename(shop, dest); err != nil {
				t.Fatal(err)
			}
		}
		e.FinishChromiumDeletes()
		ls := localState(t, root)
		list, _ := e.ListTrash()
		if moved && (strings.Contains(ls, "Profile 1") || len(list) != 1) {
			t.Fatalf("not finished: %s %+v", ls, list)
		}
		if !moved && (!strings.Contains(ls, "Profile 1") || !dirExists(shop) || len(list) != 0) {
			t.Fatalf("not undone: %s %+v", ls, list)
		}
		if _, err := os.Stat(dest + trashMetaSuffix); (err == nil) != moved {
			t.Fatalf("note: %v", err)
		}
	}
}
