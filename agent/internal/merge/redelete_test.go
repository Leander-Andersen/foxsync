package merge

import (
	"encoding/json"
	"testing"

	"foxsync/internal/snapshot"
)

// Every kind that has deletions: a deletion meets a change, the owner answered "keep" once, and another deletion meets
// another change. It is listed when it can only have been made after the answer, on either side, and else it is the
// answered one and stays quiet (DESIGN section 55.7).
func TestLaterDeletionOfEveryKind(t *testing.T) {
	s := newStore()
	rec := func(v string) *snapshot.ExtRecord {
		return &snapshot.ExtRecord{Entry: map[string]json.RawMessage{"version": json.RawMessage(`"1"`)},
			Storage: map[string]snapshot.FileEntry{"note.json": s.file(v, 9)}}
	}
	man := func() *snapshot.Manifest {
		return &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{}, Bookmarks: baseTree()}
	}
	// set writes value v of the item into a manifest; "" leaves it out
	kinds := map[string]struct {
		key string
		set func(m *snapshot.Manifest, v string)
	}{
		"pref": {"k", func(m *snapshot.Manifest, v string) { m.Prefs = map[string]any{"k": v} }},
		"file": {"user.js", func(m *snapshot.Manifest, v string) { m.Files["user.js"] = s.file(v, 9) }},
		"bookmark": {"bm__________", func(m *snapshot.Manifest, v string) {
			m.Bookmarks.Nodes["bm__________"] = bm("bm__________", "toolbar_____", 0, v, 50_000_000)
		}},
		"extension": {"a@x", func(m *snapshot.Manifest, v string) {
			m.Extensions = map[string]*snapshot.ExtRecord{"a@x": {Entry: map[string]json.RawMessage{"version": json.RawMessage(`"` + v + `"`)}}}
		}},
		"extension-file": {"a@x/note.json", func(m *snapshot.Manifest, v string) {
			r := rec(v)
			if v == "" {
				r.Storage = nil
			}
			m.Extensions = map[string]*snapshot.ExtRecord{"a@x": r}
		}},
	}
	for kind, k := range kinds {
		with := func(v string) *snapshot.Manifest {
			m := man()
			if v != "" || kind == "extension-file" {
				k.set(m, v)
			}
			return m
		}
		answered := func(resolvedGen int64, nth int) snapshot.ConflictEntry {
			return snapshot.ConflictEntry{Kind: kind, Key: k.key, Kept: "remote", Other: json.RawMessage("null"),
				Resolved: 1000, ResolvedAction: "keep_current", ResolvedGen: resolvedGen, Nth: nth}
		}
		for _, tc := range []struct {
			name         string
			localDeletes bool
			baseGen      int64
			baseAt       int64
			decided      []snapshot.ConflictEntry
			want         int // entries recorded
			nth          int
		}{
			{"never answered", true, 3, 0, nil, 1, 0},
			{"deleted here before the answer", true, 3, 0, []snapshot.ConflictEntry{answered(5, 0)}, 0, 0},
			{"deleted here after the answer", true, 5, 0, []snapshot.ConflictEntry{answered(5, 0)}, 1, 1},
			{"deleted there, so after the answer", false, 3, 0, []snapshot.ConflictEntry{answered(5, 0)}, 1, 1},
			{"third time", true, 9, 0, []snapshot.ConflictEntry{answered(5, 0), answered(8, 1)}, 1, 2},
			{"second answered, stale", true, 7, 0, []snapshot.ConflictEntry{answered(5, 0), answered(8, 1)}, 0, 0},
			{"old answer, base before it", true, 3, 900, []snapshot.ConflictEntry{answered(0, 0)}, 0, 0},
			{"old answer, base after it", true, 3, 1100, []snapshot.ConflictEntry{answered(0, 0)}, 1, 1},
		} {
			t.Run(kind+", "+tc.name, func(t *testing.T) {
				b, l, r := with("orig"), with("changed"), with("")
				if tc.localDeletes {
					l, r = with(""), with("changed")
				}
				b.Gen, b.CreatedAt = tc.baseGen, tc.baseAt
				r.Decided = tc.decided
				res := runAt(t, s, b, l, r, Options{Now: 2000})
				if len(res.New) != tc.want || len(res.Manifest.Conflicts) != tc.want {
					t.Fatalf("new %+v open %+v, want %d", res.New, res.Manifest.Conflicts, tc.want)
				}
				if tc.want == 0 {
					return
				}
				if got := res.New[0]; got.Kind != kind || got.Key != k.key || got.Nth != tc.nth || string(got.Other) != "null" {
					t.Fatalf("%+v", got)
				}
				// recorded once: the same merge again, on top of its own result
				again := runAt(t, s, b, l, res.Manifest, Options{Now: 2001})
				if len(again.New) != 0 || len(again.Manifest.Conflicts) != 1 {
					t.Fatalf("again: new %+v open %+v", again.New, again.Manifest.Conflicts)
				}
			})
		}
	}
}
