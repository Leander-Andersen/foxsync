package snapshot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

const (
	uboID   = "uBlock0@raymondhill.net"
	uboUUID = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
)

// uboProfile is a profile with uBlock Origin: its filter-list cache IndexedDB database (a main file,
// a -wal side file and a .files directory for large values) and its storage.local database.
func uboProfile(t *testing.T) (dir, cacheFile, settingsFile string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "ubo.default")
	wr(t, dir, "prefs.js", `user_pref("extensions.webextensions.uuids", "{\"`+uboID+`\":\"`+uboUUID+`\"}");
`, 0o600)
	wr(t, dir, "extensions.json", `{"schemaVersion":37,"addons":[{"id":"`+uboID+`","location":"app-profile","version":"1.0","active":true,"path":"`+strings.ReplaceAll(filepath.Join(dir, "extensions", uboID+".xpi"), `\`, `\\`)+`"}]}`, 0o644)
	wr(t, dir, "extensions/"+uboID+".xpi", xpiBytes(t, `{"browser_specific_settings":{"gecko":{"strict_min_version":"100.0"}}}`), 0o644)
	origin := "storage/default/moz-extension+++" + uboUUID + "^userContextId=4294967295/"
	cache := policy.IDBNameHash("uBlock0CacheStorage") + "ulBlocok0CacheStorage" // the scrambled part does not matter
	settings := "3647222921wleabcEoxlt-eengsairo"
	wr(t, dir, origin+"idb/"+cache+".sqlite", "CACHE-DB", 0o644)
	wr(t, dir, origin+"idb/"+cache+".sqlite-wal", "CACHE-WAL", 0o644)
	wr(t, dir, origin+"idb/"+cache+".files/1", "CACHE-BLOB", 0o644)
	wr(t, dir, origin+"idb/"+settings+".sqlite", "SETTINGS-DB", 0o644)
	wr(t, dir, origin+".metadata-v2", "META", 0o644)
	return dir, origin + "idb/" + cache + ".sqlite", origin + "idb/" + settings + ".sqlite"
}

func TestStageSkipsExtensionCacheDB(t *testing.T) {
	dir, _, _ := uboProfile(t)
	pol := policy.Embedded()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	st, err := StageWith(dir, t.TempDir(), pol, StageOpts{Platform: map[string]string{"firefox": "153.7.0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	common, refs, err := BuildLayer(st, "common", policy.Common, keys)
	if err != nil {
		t.Fatal(err)
	}
	r := common.Extensions[uboID]
	if r == nil {
		t.Fatalf("extension missing: %+v", common.Extensions)
	}
	var keysSeen []string
	for k := range r.Storage {
		keysSeen = append(keysSeen, k)
		if strings.Contains(k, "ulBlocok0CacheStorage") || strings.Contains(k, ".files/") {
			t.Errorf("cache file in the manifest: %s", k)
		}
	}
	if _, ok := r.Storage["^userContextId=4294967295|idb/3647222921wleabcEoxlt-eengsairo.sqlite"]; !ok {
		t.Errorf("storage.local database not synced: %v", keysSeen)
	}
	if _, ok := r.Storage["^userContextId=4294967295|.metadata-v2"]; !ok {
		t.Errorf("origin metadata not synced: %v", keysSeen)
	}
	for _, ref := range refs {
		if pt, _ := ref.Read(); strings.Contains(string(pt), "CACHE-") {
			t.Fatal("cache content was staged")
		}
	}

	// the inspect view lists what is skipped
	ex := ExcludedExtStorage(dir, pol)
	if len(ex) != 1 || ex[0].ID != uboID || ex[0].Files != 3 || ex[0].Bytes != int64(len("CACHE-DB")+len("CACHE-WAL")+len("CACHE-BLOB")) ||
		len(ex[0].Databases) != 1 || ex[0].Databases[0] != "uBlock0CacheStorage" {
		t.Errorf("ExcludedExtStorage: %+v", ex)
	}
}

// A restore from a snapshot without the cache must work, and must leave a cache the device has alone.
func TestApplyWithoutExtensionCache(t *testing.T) {
	dir, _, _ := uboProfile(t)
	pol := policy.Embedded()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	st, err := StageWith(dir, t.TempDir(), pol, StageOpts{Platform: map[string]string{"firefox": "153.7.0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	common, refs, err := BuildLayer(st, "common", policy.Common, keys)
	if err != nil {
		t.Fatal(err)
	}
	store := map[string][]byte{}
	for _, ref := range refs {
		pt, _ := ref.Read()
		ct, err := keys.SealBlob(pt)
		if err != nil {
			t.Fatal(err)
		}
		store[ref.ID] = ct
	}
	apply := func(target string) {
		t.Helper()
		if _, err := Materialise(ApplyInput{ProfileDir: target, Pol: pol, Layers: map[string]*Manifest{policy.Common: common},
			Blob: func(id string) ([]byte, error) { return keys.OpenBlob(id, store[id]) }}); err != nil {
			t.Fatalf("restore without the cache failed: %v", err)
		}
	}

	// fresh device: the settings arrive, no cache, no error
	fresh := filepath.Join(t.TempDir(), "fresh.default")
	os.MkdirAll(fresh, 0o755)
	apply(fresh)
	u := LocalUUIDs(fresh)[uboID]
	origin := filepath.Join(fresh, "storage/default/moz-extension+++"+u+"^userContextId=4294967295", "idb")
	if b, _ := os.ReadFile(filepath.Join(origin, "3647222921wleabcEoxlt-eengsairo.sqlite")); string(b) != "SETTINGS-DB" {
		t.Errorf("settings database not restored")
	}
	ents, _ := os.ReadDir(origin)
	if len(ents) != 1 {
		t.Errorf("unexpected idb content after restore: %v", ents)
	}

	// device with its own cache: kept (the browser is closed during a restore, the extension keeps using it)
	have := filepath.Join(t.TempDir(), "have.default")
	wr(t, have, "prefs.js", `user_pref("extensions.webextensions.uuids", "{\"`+uboID+`\":\"bbbbbbbb-1111-4111-8111-bbbbbbbbbbbb\"}");
`, 0o600)
	localCache := "storage/default/moz-extension+++bbbbbbbb-1111-4111-8111-bbbbbbbbbbbb^userContextId=4294967295/idb/" + policy.IDBNameHash("uBlock0CacheStorage") + "ulBlocok0CacheStorage.sqlite"
	wr(t, have, localCache, "LOCAL-CACHE", 0o644)
	apply(have)
	if b, _ := os.ReadFile(filepath.Join(have, localCache)); string(b) != "LOCAL-CACHE" {
		t.Error("restore deleted the device's own cache")
	}
	if b, _ := os.ReadFile(filepath.Join(have, filepath.Dir(localCache), "3647222921wleabcEoxlt-eengsairo.sqlite")); string(b) != "SETTINGS-DB" {
		t.Error("settings not restored next to the cache")
	}
}

// A snapshot made by an older agent may still contain the cache; applying it must not write it back.
func TestApplyIgnoresCacheFromOldSnapshot(t *testing.T) {
	dir, _, _ := uboProfile(t)
	pol := policy.Embedded()
	// stage with a policy that has no extidb rule, like 0.8.0 did
	old, err := policy.Parse([]byte(strings.Replace(string(policy.EmbeddedBytes()), `"extidb:uBlock0`, `"file:nomatch/uBlock0`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	st, err := StageWith(dir, t.TempDir(), old, StageOpts{Platform: map[string]string{"firefox": "153.7.0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	common, refs, err := BuildLayer(st, "common", policy.Common, keys)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(common.Extensions[uboID].Storage); n != 4 {
		t.Fatalf("old-style snapshot has %d storage files, want 4", n)
	}
	store := map[string][]byte{}
	for _, ref := range refs {
		pt, _ := ref.Read()
		ct, _ := keys.SealBlob(pt)
		store[ref.ID] = ct
	}
	target := filepath.Join(t.TempDir(), "t.default")
	os.MkdirAll(target, 0o755)
	if _, err := Materialise(ApplyInput{ProfileDir: target, Pol: pol, Layers: map[string]*Manifest{policy.Common: common},
		Blob: func(id string) ([]byte, error) { return keys.OpenBlob(id, store[id]) }}); err != nil {
		t.Fatal(err)
	}
	u := LocalUUIDs(target)[uboID]
	ents, _ := os.ReadDir(filepath.Join(target, "storage/default/moz-extension+++"+u+"^userContextId=4294967295", "idb"))
	if len(ents) != 1 || !strings.HasPrefix(ents[0].Name(), "3647222921") {
		t.Errorf("idb content: %v", ents)
	}
}
