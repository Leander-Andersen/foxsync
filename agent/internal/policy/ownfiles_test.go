package policy

import "testing"

func TestFilesThatOnlyFitTheirOwnProfile(t *testing.T) {
	d := "storage/default/moz-extension+++aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa/"
	for rel, out := range map[string]bool{
		"serviceworker.txt": true, "activity-stream.shortcut_cache.json": true, "extension-dnr/x.json.lz4": true, "breach-alerts.db": true,
		"broadcast-listeners.json": true, d + "fs/metadata.sqlite": true,
		d + "idb/1.sqlite": false, d + "ls/data.sqlite": false, "extension-settings.json": false, "search.json.mozlz4": false, "containers.json": false,
	} {
		if got := Embedded().ClassifyFile(rel).Target == Exclude; got != out {
			t.Errorf("%s: excluded %v", rel, got)
		}
	}
}
