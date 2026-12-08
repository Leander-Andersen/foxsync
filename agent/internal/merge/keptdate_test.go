package merge

import (
	"encoding/json"
	"testing"

	"foxsync/internal/snapshot"
)

// When the older side's value is kept (the newer one lost before), the merged manifest carries the kept side's date,
// not the loser's newer one: otherwise a later merge would think the kept value is newer than it is.
func TestMergedDateIsTheKeptSidesDate(t *testing.T) {
	b := mfst(map[string]any{"p": int64(0), "q": int64(0)})
	l := mfst(map[string]any{"p": int64(1), "q": int64(5)})
	r := mfst(map[string]any{"p": int64(2), "q": int64(0)})
	l.ChangedAt = map[string]int64{"pref:p": 900, "pref:q": 700}
	r.ChangedAt = map[string]int64{"pref:p": 100}
	// the head lists the local p=1 as a loss (date of the loss unknown: it stays lost)
	r.Conflicts = []snapshot.ConflictEntry{{Kind: "pref", Key: "p", Kept: "local", Other: json.RawMessage("1"), At: 5, Auto: true, Rule: "pref"}}
	res := runAt(t, newStore(), b, l, r, Options{})
	if res.Manifest.Prefs["p"] != int64(2) {
		t.Fatalf("the lost value won: %v", res.Manifest.Prefs)
	}
	if res.Manifest.ChangedAt["pref:p"] != 100 {
		t.Fatalf("the loser's newer date travelled with the kept value: %v", res.Manifest.ChangedAt)
	}
	if res.Manifest.ChangedAt["pref:q"] != 700 {
		t.Fatalf("a value only the local side changed keeps its date: %v", res.Manifest.ChangedAt)
	}
}
