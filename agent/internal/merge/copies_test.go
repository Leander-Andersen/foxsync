package merge

import (
	"encoding/json"
	"fmt"
	"testing"

	"foxsync/internal/snapshot"
)

// A busy add-on loses a copy of its database with every merge. Only the newest few are kept; other things' entries,
// entries the owner must decide and those of the merge in hand are not touched.
func TestOnlyTheNewestLosingCopiesAreKept(t *testing.T) {
	now := int64(1_800_000_000)
	unit := "|idb/1234.sqlite"
	blob := "|idb/1234.files/1"
	if snapshot.StorageUnit(unit) == "" || snapshot.StorageUnit(unit) != snapshot.StorageUnit(blob) {
		t.Fatalf("not one unit: %q %q", snapshot.StorageUnit(unit), snapshot.StorageUnit(blob))
	}
	mk := func(kind, key, rule string, n int, auto bool) snapshot.ConflictEntry {
		return snapshot.ConflictEntry{Kind: kind, Key: key, Kept: "local", Other: json.RawMessage(fmt.Sprintf(`{"size":%d}`, n)),
			At: now - 1000 + int64(n), Auto: auto, Rule: rule}
	}
	var in []snapshot.ConflictEntry
	for n := 1; n <= 10; n++ {
		in = append(in, mk("extension-file", "a@x/"+unit, "extension-data", n, true), mk("extension-file", "a@x/"+blob, "extension-data", n, true),
			mk("file", "formhistory.sqlite", "database", n, true), mk("extension-file", "b@x/"+unit, "extension-data", n, false),
			mk("pref", "p", "pref", n, true))
	}
	fresh := []snapshot.ConflictEntry{mk("file", "formhistory.sqlite", "database", 500, true)}
	count := map[string]int{}
	for _, c := range mergeConflictLists(nil, in, nil, fresh, now, now) {
		count[c.Key]++
		if c.Rule == "extension-data" && c.Auto && c.At < now-1000+8 {
			t.Errorf("an old copy was kept instead of a new one: %s %d", c.Key, c.At)
		}
	}
	for key, want := range map[string]int{"a@x/" + unit: maxCopies, "a@x/" + blob: maxCopies, "formhistory.sqlite": maxCopies, "b@x/" + unit: 10, "p": 10} {
		if count[key] != want {
			t.Errorf("%s: %d entries, want %d", key, count[key], want)
		}
	}
}
