package snapshot

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/chromium"
	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

const chromePrefs = `{"bookmark_bar":{"show_on_all_tabs":true},"homepage":"https://example.org/","browser":{"show_home_button":true},
"profile":{"default_content_setting_values":{"popups":2}},"download":{"default_directory":"/home/alice/Downloads"},
"hardware_acceleration_mode":{"enabled":false},"extensions":{"settings":{"abcdefghijklmnopabcdefghijklmnop":{"state":1}}},
"protection":{"macs":{"homepage":"AA","browser":{"show_home_button":"CC"}},"super_mac":"EE"}}`

// a scratch profile with everything that must never leave the computer next to what syncs
func chromeProfile(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "Default")
	b, err := os.ReadFile("../chromium/testdata/Bookmarks.json")
	if err != nil {
		t.Fatal(err)
	}
	wr(t, root, "Local State", `{"os_crypt":{"encrypted_key":"SECRET"},"profile":{"info_cache":{"Default":{"name":"Work"}}}}`, 0o600)
	wr(t, dir, "Bookmarks", string(b), 0o600)
	wr(t, dir, "Preferences", chromePrefs, 0o600)
	wr(t, dir, "Secure Preferences", `{"protection":{"super_mac":"X"},"extensions":{"settings":{}}}`, 0o600)
	wr(t, dir, "Custom Dictionary.txt", "colour\n", 0o600)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "History"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE TABLE meta(key LONGVARCHAR NOT NULL UNIQUE PRIMARY KEY, value LONGVARCHAR)`,
		`INSERT INTO meta VALUES ('version','70'),('last_compatible_version','16')`,
		`CREATE TABLE urls(id INTEGER PRIMARY KEY AUTOINCREMENT,url LONGVARCHAR,title LONGVARCHAR,visit_count INTEGER DEFAULT 0 NOT NULL,typed_count INTEGER DEFAULT 0 NOT NULL,last_visit_time INTEGER NOT NULL,hidden INTEGER DEFAULT 0 NOT NULL)`,
		`INSERT INTO urls (url,title,visit_count,last_visit_time) VALUES ('https://example.org/h','H',1,5)`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	for rel, content := range map[string]string{
		"Login Data": "PASSWORDS", "Login Data For Account": "PASSWORDS", "Cookies": "COOKIES", "Web Data": "AUTOFILL",
		"Network/Cookies": "C", "Network/Network Persistent State": "N", "Sessions/Session_1": "S", "Sessions/Tabs_1": "T",
		"Current Session": "S", "Last Tabs": "T", "Local Storage/leveldb/000003.log": "L", "IndexedDB/x/LOG": "I",
		"Service Worker/Database/000003.log": "W", "Cache/Cache_Data/f_000001": "C", "Code Cache/js/a": "C", "GPUCache/data_0": "G",
		"Sync Data/LevelDB/000003.log": "Y", "Extensions/abcdefghijklmnopabcdefghijklmnop/1.0/manifest.json": "{}",
		"Favicons": "F", "Top Sites": "T", "SingletonLock": "l",
	} {
		wr(t, dir, rel, content, 0o600)
	}
	return dir
}

func TestStageChromiumNeverStagesSecretsOrSessions(t *testing.T) {
	dir := chromeProfile(t)
	for name, pol := range map[string]*policy.Policy{
		"embedded": policy.Embedded(),
		"permissive": mustParse(t, `{"version":1,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"file:**","target":"common"}],
			"chromium_rules":[{"match":"file:**","target":"common"},{"match":"pref:*","target":"common"}]}`),
	} {
		st, err := StageChromium(dir, t.TempDir(), pol, StageOpts{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for rel := range st.Files {
			if rel != "History" && rel != "Custom Dictionary.txt" && !(name == "permissive" && (rel == "Favicons" || rel == "Top Sites" || strings.HasPrefix(rel, "Extensions/"))) {
				t.Errorf("%s: %q was staged", name, rel)
			}
		}
		for rel, f := range st.Files {
			b, _ := os.ReadFile(f.StagePath)
			for _, secret := range []string{"PASSWORDS", "COOKIES", "AUTOFILL", "SECRET"} {
				if strings.Contains(string(b), secret) {
					t.Errorf("%s: %s carries %s", name, rel, secret)
				}
			}
		}
		for layer, m := range st.Prefs {
			for n, v := range m {
				if strings.Contains(n, "homepage") || strings.Contains(n, "show_home_button") || strings.HasPrefix(n, "extensions") || strings.HasPrefix(n, "protection") {
					t.Errorf("%s: protected setting %s=%v staged in %s", name, n, v, layer)
				}
			}
		}
		st.Cleanup()
	}
}

func mustParse(t *testing.T, s string) *policy.Policy {
	t.Helper()
	p, err := policy.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestChromiumRoundTripKeepsProtectedPrefsAndLocalOnes(t *testing.T) {
	src := chromeProfile(t)
	pol := policy.Embedded()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{4, 5, 6})
	st, err := StageChromium(src, t.TempDir(), pol, StageOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	common, crefs, err := BuildLayer(st, "common", policy.Common, keys)
	if err != nil {
		t.Fatal(err)
	}
	native, nrefs, err := BuildLayer(st, "brave", policy.Native, keys)
	if err != nil {
		t.Fatal(err)
	}
	if common.Fam != FamChromium || common.V != 3 {
		t.Fatalf("family/version: %q %d", common.Fam, common.V)
	}
	if common.Prefs["bookmark_bar.show_on_all_tabs"] != "true" || common.Prefs["profile.default_content_setting_values.popups"] != "2" {
		t.Fatalf("common prefs: %v", common.Prefs)
	}
	if _, ok := common.Prefs["download.default_directory"]; ok {
		t.Fatal("a device-local setting travelled")
	}
	if common.Bookmarks == nil || len(common.Bookmarks.Nodes) < 5 {
		t.Fatal("bookmarks missing")
	}
	if _, ok := native.Files["History"]; !ok {
		t.Fatalf("history is in the native layer: %v", native.Files)
	}
	raw, _ := common.Marshal()
	if _, err := ParseManifest(raw); err != nil {
		t.Fatalf("a Chromium manifest must parse: %v", err)
	}
	old := strings.Replace(string(raw), `"v":3`, `"v":2`, 1)
	if _, err := ParseManifest([]byte(old)); err == nil {
		t.Fatal("a Chromium manifest claiming version 2 must be refused")
	}
	store := map[string][]byte{}
	for _, refs := range [][]ChunkRef{crefs, nrefs} {
		for _, r := range refs {
			pt, _ := r.Read()
			ct, _ := keys.SealBlob(pt)
			store[r.ID] = ct
		}
	}
	// the other computer: its own protected settings, a local-only setting and its own Secure Preferences
	rootB := t.TempDir()
	dst := filepath.Join(rootB, "Default")
	wr(t, dst, "Preferences", `{"bookmark_bar":{"show_on_all_tabs":false},"homepage":"https://local.example/","browser":{"show_home_button":false},"download":{"default_directory":"/home/bob/dl"},"profile":{"default_content_setting_values":{"images":1}},"protection":{"macs":{"homepage":"ZZ","browser":{"show_home_button":"YY"}},"super_mac":"MM"}}`, 0o600)
	wr(t, dst, "Secure Preferences", "LOCAL-SECURE", 0o600)
	wr(t, dst, "Login Data", "LOCAL-LOGINS", 0o600)
	wr(t, rootB, "Local State", "LOCAL-STATE", 0o600)
	res, err := MaterialiseChromium(ApplyInput{ProfileDir: dst, Pol: pol, Layers: map[string]*Manifest{policy.Common: common, policy.Native: native},
		Blob: func(id string) ([]byte, error) { return keys.OpenBlob(id, store[id]) }})
	if err != nil {
		t.Fatal(err)
	}
	_ = res
	for rel, want := range map[string]string{"Secure Preferences": "LOCAL-SECURE", "Login Data": "LOCAL-LOGINS"} {
		if b, _ := os.ReadFile(filepath.Join(dst, rel)); string(b) != want {
			t.Errorf("%s was touched: %q", rel, b)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(rootB, "Local State")); string(b) != "LOCAL-STATE" {
		t.Error("Local State was touched")
	}
	pb, _ := os.ReadFile(filepath.Join(dst, "Preferences"))
	doc, err := chromium.ParsePrefs(pb)
	if err != nil {
		t.Fatal(err)
	}
	flat := chromium.Flatten(doc)
	if flat["bookmark_bar.show_on_all_tabs"] != "true" {
		t.Error("synced setting not applied")
	}
	if flat["homepage"] != `"https://local.example/"` || flat["browser.show_home_button"] != "false" || flat["protection.macs.homepage"] != `"ZZ"` || flat["protection.super_mac"] != `"MM"` {
		t.Errorf("protected settings or their MACs changed: %v", flat)
	}
	if flat["download.default_directory"] != `"/home/bob/dl"` {
		t.Error("local-only setting lost")
	}
	if _, ok := flat["profile.default_content_setting_values.images"]; ok {
		t.Error("a synced setting absent from the snapshot must be removed")
	}
	// the Bookmarks file written carries a checksum Chromium validates
	bb, err := os.ReadFile(filepath.Join(dst, "Bookmarks"))
	if err != nil {
		t.Fatal(err)
	}
	if chromium.Checksum(bb) != chromium.StoredChecksum(bb) || chromium.StoredChecksum(bb) == "" {
		t.Error("bad Bookmarks checksum")
	}
	if _, err := os.Stat(filepath.Join(dst, "History")); err != nil {
		t.Errorf("history not restored: %v", err)
	}
}
