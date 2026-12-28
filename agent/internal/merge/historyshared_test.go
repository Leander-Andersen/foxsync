package merge

import (
	"maps"
	"testing"

	"foxsync/internal/snapshot"
)

// Marks of deleted visits added on two computers at once are both kept.
func TestMarksMergeAsAUnion(t *testing.T) {
	layer := func(floor int64, marks ...uint64) map[string]any {
		h := snapshot.HistoryShared{Floor: floor, Gone: map[uint64]int64{}}
		for _, m := range marks {
			h.Gone[m] = 100
		}
		man := &snapshot.Manifest{}
		snapshot.SetHistoryShared(man, h)
		return man.Prefs
	}
	for _, base := range []map[string]any{nil, layer(1, 1)} {
		got := snapshot.ReadHistoryShared((&merger{}).prefs(base, layer(5, 1, 2), layer(3, 1, 3)))
		if want := map[uint64]int64{1: 100, 2: 100, 3: 100}; got.Floor != 5 || !maps.Equal(got.Gone, want) {
			t.Fatalf("%+v", got)
		}
	}
}
