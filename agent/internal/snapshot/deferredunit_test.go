package snapshot

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"foxsync/internal/policy"
)

// Firefox holds an add-on's database while its blob files are plain files: a push while the browser runs must take
// both from the base, never the old database with the new files.
func TestLockedAddonDatabaseKeepsItsBlobFiles(t *testing.T) {
	const uuid, id = "99999999-1111-4111-8111-999999999999", "unit@example.org"
	dir := deferredProfile(t)
	write := func(rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("prefs.js", `user_pref("extensions.webextensions.uuids", "{\"`+id+`\":\"`+uuid+`\"}");`+"\n")
	write("extensions/"+id+".xpi", "XPI")
	write("extensions.json", `{"schemaVersion":37,"addons":[{"id":"`+id+`","location":"app-profile","version":"1.0","active":true}]}`)
	idb := "storage/default/moz-extension+++" + uuid + "/idb/"
	write(idb+"9x.files/1", "first")
	mkDB(t, filepath.Join(dir, filepath.FromSlash(idb+"9x.sqlite")), "v1")
	_, base, _, _ := stageLayers(t, dir, false)
	keys := func(m *Manifest) (out []string) {
		if rec := m.Extensions[id]; rec != nil {
			for k := range rec.Storage {
				out = append(out, k)
			}
		}
		slices.Sort(out)
		return out
	}
	want := keys(base)
	if len(want) != 2 {
		t.Fatalf("base: %v", want)
	}

	lockExclusive(t, filepath.Join(dir, filepath.FromSlash(idb+"9x.sqlite")), "v2")
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(idb+"9x.files/1"))); err != nil {
		t.Fatal(err)
	}
	write(idb+"9x.files/2", "second")
	s, live, _, _ := stageLayers(t, dir, true)
	if len(s.Deferred) != 1 {
		t.Fatalf("deferred: %v", s.DeferredPaths())
	}
	s.CarryDeferred(live, base, policy.Common)
	if got := keys(live); !slices.Equal(got, want) {
		t.Errorf("with a base: %v, want %v", got, want)
	}
	s, live, _, _ = stageLayers(t, dir, true)
	s.CarryDeferred(live, nil, policy.Common)
	if got := keys(live); len(got) != 0 {
		t.Errorf("without a base the unit waits: %v", got)
	}
}
