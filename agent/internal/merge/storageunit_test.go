package merge

import (
	"encoding/json"
	"testing"

	"foxsync/internal/snapshot"
)

// Both computers changed the same add-on's data: a database and its blob files must come from the same computer, whichever
// file happens to be the newest. An untouched or one-sided unit merges as before.
func TestAddonDatabaseAndItsBlobsStayTogether(t *testing.T) {
	const db, blob, other = "^c|idb/1x.sqlite", "^c|idb/1x.files/1", "^c|idb/2y.sqlite"
	for _, localWins := range []bool{true, false} {
		s := newStore()
		man := func(d, f, o string, dt, ft, ot int64) *snapshot.Manifest {
			return &snapshot.Manifest{V: 1, Layer: "common", Extensions: map[string]*snapshot.ExtRecord{"x@y": {Entry: map[string]json.RawMessage{"version": json.RawMessage(`"1"`)},
				Storage: map[string]snapshot.FileEntry{db: s.file(d, dt), blob: s.file(f, ft), other: s.file(o, ot)}}}}
		}
		last := int64(30)
		if localWins {
			last = 50
		}
		// the remote database is newer than the local one, the newest file of all decides
		res := run(t, s, man("d0", "f0", "o0", 1, 1, 1), man("dL", "fL", "o0", 10, last, 1), man("dR", "fR", "oR", 40, 5, 6))
		st := res.Manifest.Extensions["x@y"].Storage
		get := func(k string) string { b, _ := s.Get(st[k].Chunks[0]); return string(b) }
		want := "R"
		if localWins {
			want = "L"
		}
		if get(db) != "d"+want || get(blob) != "f"+want {
			t.Errorf("mixed: database %s with blobs %s, want %s", get(db), get(blob), want)
		}
		if get(other) != "oR" {
			t.Errorf("a database only the remote changed: %s", get(other))
		}
		if len(res.Manifest.Conflicts) != 2 {
			t.Errorf("both losers must be kept: %+v", res.Manifest.Conflicts)
		}
	}
}
