package merge

import (
	"testing"

	"foxsync/internal/snapshot"
)

// The first exchange after the block list: values that differ and that nobody changed since take the synced one quietly.
func TestChromiumFirstExchangeIsQuiet(t *testing.T) {
	man := func(v int, p map[string]any) *snapshot.Manifest {
		return &snapshot.Manifest{V: v, Fam: snapshot.FamChromium, Prefs: p, Files: map[string]snapshot.FileEntry{}}
	}
	local := man(4, map[string]any{"ntp.choice": `1`, "mine.only": `1`, "safebrowsing.enabled": `true`})
	remote := man(4, map[string]any{"ntp.choice": `2`, "theirs.only": `2`, "safebrowsing.enabled": `true`})
	for name, base := range map[string]*snapshot.Manifest{
		"base of the short list": man(3, map[string]any{"safebrowsing.enabled": `true`}),
		"never synced":           nil,
	} {
		res, err := Merge(base, local, remote, Options{LocalAt: 200, RemoteAt: 100})
		if err != nil {
			t.Fatal(err)
		}
		got := res.Manifest
		if len(got.Conflicts) != 0 || got.Prefs["ntp.choice"] != `2` || got.Prefs["mine.only"] != `1` || got.Prefs["theirs.only"] != `2` {
			t.Errorf("%s: %v, conflicts %v", name, got.Prefs, got.Conflicts)
		}
	}
	// afterwards a difference is a real one: the newest wins and is listed
	res, err := Merge(man(4, map[string]any{}), local, remote, Options{Now: 300, LocalAt: 200, RemoteAt: 100})
	if err != nil {
		t.Fatal(err)
	}
	got := res.Manifest
	if got.Prefs["ntp.choice"] != `1` || len(got.Conflicts) != 1 {
		t.Errorf("current base: %v, conflicts %v", got.Prefs, got.Conflicts)
	}
}
