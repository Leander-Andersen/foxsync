package policy

import "testing"

// suggest.sqlite (Firefox Suggest) has an index with Firefox's own i18n_collate collation, which a plain SQLite
// cannot open: a backup of it failed the whole snapshot. It is downloaded again by the browser, so it is excluded.
func TestSuggestDatabaseExcluded(t *testing.T) {
	p := Embedded()
	for _, f := range []string{"suggest.sqlite", "suggest.sqlite-wal", "suggest.sqlite-shm"} {
		if r := p.ClassifyFile(f); r.Target != Exclude {
			t.Fatalf("%s: want exclude, got %v", f, r.Target)
		}
	}
}
