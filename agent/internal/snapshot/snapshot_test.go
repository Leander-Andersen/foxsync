package snapshot

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"foxsync/internal/crypt"
	"foxsync/internal/places"
	"foxsync/internal/policy"
)

func wr(t *testing.T, root, rel, content string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func makePlaces(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
CREATE TABLE moz_places (id INTEGER PRIMARY KEY, url LONGVARCHAR, title LONGVARCHAR, rev_host LONGVARCHAR, visit_count INTEGER DEFAULT 0, hidden INTEGER DEFAULT 0 NOT NULL, typed INTEGER DEFAULT 0 NOT NULL, frecency INTEGER DEFAULT -1 NOT NULL, last_visit_date INTEGER, guid TEXT, foreign_count INTEGER DEFAULT 0 NOT NULL, url_hash INTEGER DEFAULT 0 NOT NULL);
CREATE TABLE moz_bookmarks (id INTEGER PRIMARY KEY, type INTEGER, fk INTEGER, parent INTEGER, position INTEGER, title LONGVARCHAR, keyword_id INTEGER, folder_type TEXT, dateAdded INTEGER, lastModified INTEGER, guid TEXT, syncStatus INTEGER DEFAULT 0 NOT NULL, syncChangeCounter INTEGER DEFAULT 1 NOT NULL);
INSERT INTO moz_bookmarks (id,type,parent,position,guid) VALUES (1,2,0,0,'root________'),(2,2,1,0,'menu________'),(3,2,1,1,'toolbar_____'),(4,2,1,2,'unfiled_____'),(5,2,1,3,'mobile______');
INSERT INTO moz_places (id,url,title,guid) VALUES (1,'https://example.org/','Example','AAAAAAAAAAAA'),(2,'https://waterfox.net/','Waterfox','BBBBBBBBBBBB');
INSERT INTO moz_bookmarks (type,fk,parent,position,title,dateAdded,lastModified,guid) VALUES (1,1,3,0,'Example',1,2,'bmExample001'),(1,2,3,1,'Waterfox',1,3,'bmWaterfox01');
PRAGMA user_version = 86;`)
	if err != nil {
		t.Fatal(err)
	}
}

// jsonPath is a file path as it goes inside a JSON string (Windows backslashes doubled).
func jsonPath(p string) string { return strings.ReplaceAll(p, `\`, `\\`) }

func xpiBytes(t *testing.T, manifest string) string {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, _ := zw.Create("manifest.json")
	w.Write([]byte(manifest))
	zw.Close()
	return b.String()
}

func fakeProfile(t *testing.T) string {
	dir := filepath.Join(t.TempDir(), "abc.default")
	wr(t, dir, "prefs.js", `user_pref("browser.startup.homepage", "https://example.org");
user_pref("waterfox.theme", "dark");
user_pref("app.update.auto", false);
user_pref("identity.fxaccounts.account.device.name", "secret-device");
user_pref("services.sync.username", "me@example.org");
user_pref("gfx.canvas.accelerated", true);
user_pref("a.number", 12);
`, 0o600)
	wr(t, dir, "user.js", "user_pref(\"x\", 1);\n", 0o644)
	wr(t, dir, "chrome/userChrome.css", "#nav-bar { color: red }\n", 0o644)
	wr(t, dir, "xulstore.json", "{}", 0o600)
	wr(t, dir, "persdict.dat", "native by default", 0o600)
	wr(t, dir, "extensions.json", `{"schemaVersion":37,"addons":[{"id":"a@b","location":"app-profile","version":"1.0","active":true,"path":"`+jsonPath(filepath.Join(dir, "extensions", "a@b.xpi"))+`"},{"id":"old@b","location":"app-profile","version":"1","active":true,"path":"`+jsonPath(filepath.Join(dir, "extensions", "old@b.xpi"))+`"},{"id":"newtab@mozilla.org","location":"app-builtin-addons","version":"1"}]}`, 0o644)
	wr(t, dir, "extensions/a@b.xpi", xpiBytes(t, `{"browser_specific_settings":{"gecko":{"strict_min_version":"100.0"}}}`), 0o644)
	wr(t, dir, "extensions/old@b.xpi", xpiBytes(t, `{"browser_specific_settings":{"gecko":{"strict_max_version":"100.*"}}}`), 0o644)
	wr(t, dir, "storage/default/moz-extension+++aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa/idb/x.sqlite", "EXT-STORAGE-A", 0o644)
	wr(t, dir, "storage/default/moz-extension+++aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa^userContextId=4/storage.js", "EXT-STORAGE-CTX", 0o644)
	wr(t, dir, "storage/default/moz-extension+++cccccccc-1111-4111-8111-cccccccccccc/b.txt", "BUILTIN-STORAGE", 0o644)
	prefsAdd := `user_pref("extensions.webextensions.uuids", "{\"a@b\":\"aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa\",\"old@b\":\"bbbbbbbb-1111-4111-8111-bbbbbbbbbbbb\",\"newtab@mozilla.org\":\"cccccccc-1111-4111-8111-cccccccccccc\"}");
`
	pb, _ := os.ReadFile(filepath.Join(dir, "prefs.js"))
	os.WriteFile(filepath.Join(dir, "prefs.js"), append(pb, []byte(prefsAdd)...), 0o600)
	// credentials and session data that must never be read into a snapshot
	wr(t, dir, "logins.json", "SECRET-LOGINS", 0o600)
	wr(t, dir, "key4.db", "SECRET-KEY", 0o600)
	wr(t, dir, "cookies.sqlite", "SECRET-COOKIES", 0o600)
	wr(t, dir, "sessionstore-backups/recovery.jsonlz4", "SECRET-SESSION", 0o600)
	wr(t, dir, "storage/default/https+++example.com/ls/data.sqlite", "SECRET-WEBSTORAGE", 0o600)
	wr(t, dir, "cache2/entries/x", "cache", 0o600)
	wr(t, dir, "places.sqlite-wal", "wal", 0o600)
	os.Symlink("127.0.0.1+1", filepath.Join(dir, "lock"))
	makePlaces(t, filepath.Join(dir, "places.sqlite"))
	return dir
}

func TestStageClassifyAndRoundTrip(t *testing.T) {
	dir := fakeProfile(t)
	pol := policy.Embedded()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	// a file larger than one chunk, to exercise chunking
	big := make([]byte, crypt.ChunkSize+12345)
	rand.Read(big)
	os.WriteFile(filepath.Join(dir, "chrome", "big.bin"), big, 0o644)

	st, err := StageWith(dir, t.TempDir(), pol, StageOpts{Platform: map[string]string{"firefox": "153.7.0", "waterfox": "128.0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()

	common, crefs, err := BuildLayer(st, "common", policy.Common, keys)
	if err != nil {
		t.Fatal(err)
	}
	native, nrefs, err := BuildLayer(st, "waterfox", policy.Native, keys)
	if err != nil {
		t.Fatal(err)
	}
	// prefs split per policy
	if common.Prefs["browser.startup.homepage"] != "https://example.org" || common.Prefs["a.number"] != int64(12) {
		t.Errorf("common prefs: %#v", common.Prefs)
	}
	if native.Prefs["waterfox.theme"] != "dark" {
		t.Errorf("native prefs: %#v", native.Prefs)
	}
	for _, name := range []string{"app.update.auto", "gfx.canvas.accelerated", "identity.fxaccounts.account.device.name", "services.sync.username"} {
		if _, ok := common.Prefs[name]; ok {
			t.Errorf("%s leaked into common", name)
		}
		if _, ok := native.Prefs[name]; ok {
			t.Errorf("%s leaked into native", name)
		}
	}
	// files
	for _, want := range []string{"user.js", "chrome/userChrome.css", "chrome/big.bin"} {
		if _, ok := common.Files[want]; !ok {
			t.Errorf("common missing %s", want)
		}
	}
	// extensions are records keyed by extension id (never by UUID); an extension that does not
	// admit a known platform version goes to the native layer; built-ins are not synced
	if r := common.Extensions["a@b"]; r == nil || r.XPI == nil || len(r.Storage) != 2 || r.Entry["version"] == nil {
		t.Errorf("common ext record: %+v", r)
	} else if _, ok := r.Storage["^userContextId=4|storage.js"]; !ok {
		t.Errorf("storage keys: %v", r.Storage)
	}
	if _, ok := common.Extensions["old@b"]; ok {
		t.Error("old@b (strict_max 100.*) must not be common when platform is 128")
	}
	if native.Extensions["old@b"] == nil {
		t.Errorf("old@b not in the native layer: %+v", native.Extensions)
	}
	if common.Extensions["newtab@mozilla.org"] != nil || native.Extensions["newtab@mozilla.org"] != nil {
		t.Error("builtin add-on synced")
	}
	for _, want := range []string{"xulstore.json", "persdict.dat", "places.sqlite"} {
		if _, ok := native.Files[want]; !ok {
			t.Errorf("native missing %s", want)
		}
	}
	if len(common.Files["chrome/big.bin"].Chunks) < 2 {
		t.Errorf("big file chunks: %d", len(common.Files["chrome/big.bin"].Chunks))
	}
	if common.Bookmarks == nil || common.Bookmarks.Nodes["bmExample001"].URL != "https://example.org/" {
		t.Errorf("bookmarks not extracted: %+v", common.Bookmarks)
	}
	// nothing sensitive in any manifest or chunk
	all := map[string]bool{}
	for _, m := range []*Manifest{common, native} {
		raw, _ := m.Marshal()
		for _, bad := range []string{"logins.json", "key4.db", "cookies.sqlite", "sessionstore", "storage/default", "cache2", "-wal", "lock", "secret-device", "me@example.org"} {
			if bytes.Contains(raw, []byte(bad)) {
				t.Errorf("manifest %s mentions %q", m.Layer, bad)
			}
		}
		for p := range m.Files {
			all[p] = true
		}
	}
	for _, refs := range [][]ChunkRef{crefs, nrefs} {
		for _, r := range refs {
			pt, _ := r.Read()
			if strings.Contains(string(pt), "SECRET-") {
				t.Fatal("secret content staged")
			}
		}
	}
	// extensions.json is stored profile-path independent
	for _, r := range crefs {
		pt, _ := r.Read()
		if bytes.Contains(pt, []byte(dir)) {
			t.Fatal("absolute profile path leaked into a chunk")
		}
	}

	// encrypt every chunk, then materialise into a fresh profile and compare
	store := map[string][]byte{}
	for _, refs := range [][]ChunkRef{crefs, nrefs} {
		for _, r := range refs {
			pt, _ := r.Read()
			ct, err := keys.SealBlob(pt)
			if err != nil {
				t.Fatal(err)
			}
			store[r.ID] = ct
		}
	}
	target := filepath.Join(t.TempDir(), "other.default")
	os.MkdirAll(target, 0o755)
	// pre-existing local content: device-local prefs are kept, stale synced files removed
	wr(t, target, "prefs.js", "user_pref(\"app.update.auto\", true);\nuser_pref(\"browser.startup.homepage\", \"old\");\nuser_pref(\"gone.pref\", 1);\n", 0o600)
	wr(t, target, "chrome/stale.css", "stale", 0o644)
	wr(t, target, "logins.json", "LOCAL-LOGINS-STAY", 0o600)
	res, err := Materialise(ApplyInput{
		ProfileDir: target, Pol: pol, Platform: map[string]string{"firefox": "153.7.0", "waterfox": "128.0"},
		Layers: map[string]*Manifest{policy.Common: common, policy.Native: native},
		Blob: func(id string) ([]byte, error) {
			return keys.OpenBlob(id, store[id])
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Written == 0 || res.Deleted != 1 {
		t.Errorf("result %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(target, "logins.json")); string(b) != "LOCAL-LOGINS-STAY" {
		t.Error("restore touched an excluded file")
	}
	if _, err := os.Stat(filepath.Join(target, "chrome/stale.css")); err == nil {
		t.Error("stale synced file not removed")
	}
	got, _ := os.ReadFile(filepath.Join(target, "chrome/big.bin"))
	if !bytes.Equal(got, big) {
		t.Error("big file differs after round trip")
	}
	if fi, _ := os.Stat(filepath.Join(target, "user.js")); fi.Mode().Perm() != 0o644 && runtime.GOOS != "windows" { // no mode bits on Windows
		t.Errorf("mode not kept: %v", fi.Mode())
	}
	ext, _ := os.ReadFile(filepath.Join(target, "extensions.json"))
	if !bytes.Contains(ext, []byte(jsonPath(filepath.Join(target, "extensions", "a@b.xpi")))) || !bytes.Contains(ext, []byte(jsonPath(filepath.Join(target, "extensions", "old@b.xpi")))) {
		t.Errorf("extensions.json path not remapped: %s", ext)
	}
	if bytes.Contains(ext, []byte("newtab")) {
		t.Error("builtin entry written")
	}
	// UUID remap: the target had no UUID for a@b, so one was allocated and the storage dirs renamed
	u := LocalUUIDs(target)["a@b"]
	if !uuidRE.MatchString(u) || u == "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa" {
		t.Fatalf("uuid not allocated locally: %q", u)
	}
	if b, _ := os.ReadFile(filepath.Join(target, "storage/default/moz-extension+++"+u+"/idb/x.sqlite")); string(b) != "EXT-STORAGE-A" {
		t.Error("extension storage not under the local uuid")
	}
	if b, _ := os.ReadFile(filepath.Join(target, "storage/default/moz-extension+++"+u+"^userContextId=4/storage.js")); string(b) != "EXT-STORAGE-CTX" {
		t.Error("attribute suffix of the storage dir lost")
	}
	if _, err := os.Stat(filepath.Join(target, "storage/default/moz-extension+++aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa")); err == nil {
		t.Error("source uuid leaked into the target")
	}
	pj, _ := os.ReadFile(filepath.Join(target, "prefs.js"))
	for _, want := range []string{`"app.update.auto", true`, `"browser.startup.homepage", "https://example.org"`, `"waterfox.theme", "dark"`} {
		if !strings.Contains(string(pj), want) {
			t.Errorf("prefs.js lacks %s:\n%s", want, pj)
		}
	}
	if strings.Contains(string(pj), "gone.pref") {
		t.Error("deleted common pref survived")
	}
	// bookmarks applied only if the schema is allowlisted: 79 is, so the target got them
	tr, err := places.Extract(filepath.Join(target, "places.sqlite"))
	if err != nil || tr.Nodes["bmWaterfox01"].URL != "https://waterfox.net/" {
		t.Errorf("bookmarks after restore: %v %+v", err, tr)
	}
}

func TestManifestDeterministicAndStabilise(t *testing.T) {
	dir := fakeProfile(t)
	pol := policy.Embedded()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{9})
	build := func() ([]byte, *Manifest) {
		st, err := Stage(dir, t.TempDir(), pol)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Cleanup()
		m, _, _ := BuildLayer(st, "common", policy.Common, keys)
		b, _ := m.Marshal()
		return b, m
	}
	a, am := build()
	// touch a file without changing it
	future := am.Files["user.js"].MTime + 1000
	os.Chtimes(filepath.Join(dir, "user.js"), timeUnix(future), timeUnix(future))
	b, bm := build()
	if bytes.Equal(a, b) {
		t.Fatal("expected an mtime difference before stabilising")
	}
	bm.Stabilise(am)
	b2, _ := bm.Marshal()
	if !bytes.Equal(a, b2) {
		t.Fatal("stabilised manifest should be byte-identical to base")
	}
}

func TestParseManifestRejectsTraversal(t *testing.T) {
	for _, bad := range []string{`{"v":1,"files":{"../x":{"mode":420,"size":0,"chunks":[]}}}`, `{"v":1,"files":{"/etc/passwd":{"mode":420,"size":0,"chunks":[]}}}`, `{"v":3,"files":{}}`, `{"v":0,"files":{}}`} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
