package snapshot

import (
	"os"
	"path/filepath"
	"testing"
)

// Windows: what is installed is read from Secure Preferences too; nothing else comes from there, and it is not written.
func TestStoreDocReadsSecurePreferences(t *testing.T) {
	old := storeSecure
	t.Cleanup(func() { storeSecure = old })
	dir := t.TempDir()
	id := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	secure := `{"extensions":{"settings":{"` + id + `":{"location":1,"from_webstore":true,"manifest":{"name":"Shop"}}}},"homepage":"https://example.org"}`
	if err := os.WriteFile(filepath.Join(dir, "Secure Preferences"), []byte(secure), 0o600); err != nil {
		t.Fatal(err)
	}
	prefs := map[string]any{"extensions": map[string]any{}}
	storeSecure = false
	if got := ReadStore(StoreDoc(dir, prefs)); len(got.Installed) != 0 {
		t.Fatal(got.Installed)
	}
	storeSecure = true
	doc := StoreDoc(dir, prefs)
	if got := ReadStore(doc); got.Installed[id] == "" {
		t.Fatal("not read from Secure Preferences")
	}
	if _, there := doc["homepage"]; there || len(prefs["extensions"].(map[string]any)) != 0 {
		t.Fatal("more than the extensions was taken, or the Preferences were changed")
	}
}
