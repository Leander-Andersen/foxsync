package snapshot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestActivateTheme(t *testing.T) {
	d := t.TempDir()
	ej := `{"schemaVersion":37,"addons":[
{"id":"default-theme@mozilla.org","type":"theme","location":"app-builtin","active":true,"userDisabled":false},
{"id":"firefox-compact-dark@mozilla.org","type":"theme","location":"app-builtin","active":false,"userDisabled":true},
{"id":"ext@x","type":"extension","location":"app-profile","active":true,"userDisabled":false}]}`
	os.WriteFile(filepath.Join(d, "extensions.json"), []byte(ej), 0o644)
	os.WriteFile(filepath.Join(d, "prefs.js"), []byte(`user_pref("a.b", 1);`+"\n"), 0o600)
	os.WriteFile(filepath.Join(d, "addonStartup.json.lz4"), []byte("x"), 0o644)
	if ActiveTheme(d) != DefaultThemeID {
		t.Fatal("unset pref is the default theme")
	}
	ch, err := ActivateTheme(d, "firefox-compact-dark@mozilla.org")
	if err != nil || !ch {
		t.Fatal(ch, err)
	}
	if ActiveTheme(d) != "firefox-compact-dark@mozilla.org" {
		t.Fatal("pref not set")
	}
	if _, err := os.Stat(filepath.Join(d, "addonStartup.json.lz4")); err == nil {
		t.Fatal("startup cache kept")
	}
	var doc struct{ Addons []map[string]any }
	b, _ := os.ReadFile(filepath.Join(d, "extensions.json"))
	json.Unmarshal(b, &doc)
	for _, a := range doc.Addons {
		on := a["id"] == "firefox-compact-dark@mozilla.org"
		if a["type"] == "theme" && (a["active"] != on || a["userDisabled"] == on) {
			t.Fatalf("theme state %v", a)
		}
		if a["type"] == "extension" && a["active"] != true {
			t.Fatal("extension touched")
		}
	}
	p, _ := os.ReadFile(filepath.Join(d, "prefs.js"))
	if !strings.Contains(string(p), `"a.b"`) {
		t.Fatal("other prefs lost")
	}
	if ch, _ := ActivateTheme(d, "firefox-compact-dark@mozilla.org"); ch {
		t.Fatal("second run changed something")
	}
	if _, err := ActivateTheme(d, "nope@x"); err != ErrThemeMissing {
		t.Fatal("missing theme not refused", err)
	}
	if !HasTheme(d, "firefox-compact-dark@mozilla.org") || HasTheme(d, "nope@x") {
		t.Fatal("HasTheme")
	}
	if (&Look{Avatar: "../x"}).Validate() == nil || (&Look{ThemeFg: "red;}"}).Validate() == nil {
		t.Fatal("bad look accepted")
	}
}
