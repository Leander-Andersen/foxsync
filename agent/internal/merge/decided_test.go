package merge

import (
	"encoding/json"
	"fmt"
	"testing"

	"foxsync/internal/snapshot"
)

func decidedEntry(key, other string, at, resolved int64) snapshot.ConflictEntry {
	return snapshot.ConflictEntry{Kind: "pref", Key: key, Kept: "remote", Other: json.RawMessage(other), At: at,
		Rule: "pref", Auto: true, Resolved: resolved, ResolvedAction: "keep_current", ResolvedBy: "DESKTOP"}
}

// A decision of the owner stays in the decided list and still tells the merge that the value lost: a computer that
// stages the losing value again must neither win with it nor record the conflict again.
func TestDecidedEntryRecognisesTheStaleLosingValue(t *testing.T) {
	b := mfst(map[string]any{"k": "orig"})
	l := mfst(map[string]any{"k": "stale"}) // the computer that never applied the resolution
	r := mfst(map[string]any{"k": "kept"})
	l.ChangedAt = map[string]int64{"pref:k": 900} // newer than the head's value: it would win without the marker
	r.ChangedAt = map[string]int64{"pref:k": 100}
	r.Decided = []snapshot.ConflictEntry{decidedEntry("k", `"stale"`, 5, 50)}
	res := runAt(t, newStore(), b, l, r, Options{})
	if res.Manifest.Prefs["k"] != "kept" {
		t.Fatalf("the resolved loser won again: %v", res.Manifest.Prefs)
	}
	if len(res.New) != 0 {
		t.Fatalf("the resolved conflict was recorded again: %+v", res.New)
	}
	if len(res.Manifest.Conflicts) != 0 || len(res.Manifest.Decided) != 1 {
		t.Fatalf("the decision must stay in the decided list only: %+v / %+v", res.Manifest.Conflicts, res.Manifest.Decided)
	}
}

// An entry that was open on one computer and decided on another is decided afterwards, whichever side carries which.
func TestDecidedEntryIsNeverResurrectedAsOpen(t *testing.T) {
	open := decidedEntry("k", `"x"`, 5, 0)
	dec := decidedEntry("k", `"x"`, 5, 50)
	b := mfst(map[string]any{"k": "orig"})
	b.Conflicts = []snapshot.ConflictEntry{open}
	for name, c := range map[string][2]*snapshot.Manifest{
		"remote decided": {{Conflicts: []snapshot.ConflictEntry{open}}, {Decided: []snapshot.ConflictEntry{dec}}},
		"local decided":  {{Decided: []snapshot.ConflictEntry{dec}}, {Conflicts: []snapshot.ConflictEntry{open}}},
	} {
		l := mfst(map[string]any{"k": "orig"})
		r := mfst(map[string]any{"k": "orig"})
		l.Conflicts, l.Decided = c[0].Conflicts, c[0].Decided
		r.Conflicts, r.Decided = c[1].Conflicts, c[1].Decided
		res := runAt(t, newStore(), b, l, r, Options{})
		if len(res.Manifest.Conflicts) != 0 || len(res.Manifest.Decided) != 1 || res.Manifest.Decided[0].ResolvedBy != "DESKTOP" {
			t.Fatalf("%s: %+v / %+v", name, res.Manifest.Conflicts, res.Manifest.Decided)
		}
	}
}

// Decided entries never expire by age: a computer offline for months must not re-open a decided conflict.
func TestDecidedEntriesDoNotExpire(t *testing.T) {
	now := int64(900 * 24 * 3600)
	old := decidedEntry("old", `"a"`, 1, now-800*24*3600)
	young := decidedEntry("young", `"b"`, 1, now-10*24*3600)
	got := mergeDecidedLists(nil, []snapshot.ConflictEntry{old, young}, nil)
	if len(got) != 2 {
		t.Fatalf("a decision must not expire: %+v", got)
	}
}

// Decided entries have a cap of their own: a flood of them drops the oldest decisions, never an open entry.
func TestDecidedCapNeverEvictsOpenEntries(t *testing.T) {
	now := int64(1_800_000_000)
	var dec, open []snapshot.ConflictEntry
	for i := 0; i < maxDecided+50; i++ {
		dec = append(dec, decidedEntry(fmt.Sprint("d", i), `"x"`, now-1000, now-int64(maxDecided+50-i)))
	}
	for i := 0; i < 10; i++ {
		open = append(open, snapshot.ConflictEntry{Kind: "pref", Key: fmt.Sprint("o", i), Kept: "local", Other: json.RawMessage("1"), At: now - 5})
	}
	l, r := mfst(nil), mfst(nil)
	r.Conflicts, r.Decided = open, dec
	res := runAt(t, newStore(), mfst(nil), l, r, Options{Now: now, RemoteServerAt: now})
	if len(res.Manifest.Conflicts) != 10 {
		t.Fatalf("open entries were evicted: %d", len(res.Manifest.Conflicts))
	}
	if len(res.Manifest.Decided) != maxDecided || res.Manifest.Decided[0].Key != "d50" {
		t.Fatalf("decided cap: %d first %s", len(res.Manifest.Decided), res.Manifest.Decided[0].Key)
	}
}

// Carry (every push, also a fast-forward) keeps the decided list.
func TestCarryKeepsDecidedEntries(t *testing.T) {
	base := mfst(map[string]any{"k": "v"})
	base.Decided = []snapshot.ConflictEntry{decidedEntry("k", `"x"`, 5, 50)}
	man := mfst(map[string]any{"k": "v2"})
	Carry(man, base, 100)
	if len(man.Decided) != 1 || len(man.Conflicts) != 0 {
		t.Fatalf("%+v %+v", man.Conflicts, man.Decided)
	}
}

// An agent from before the decided list decodes a head, drops the field it does not know and writes the rest back
// (Carry on a fast-forward). The decision must not turn into an open conflict: that is why it is not in the conflicts list.
func TestOldAgentRoundTripNeverOpensADecidedEntry(t *testing.T) {
	type oldEntry struct {
		Kind  string          `json:"kind"`
		Key   string          `json:"key"`
		Kept  string          `json:"kept"`
		Other json.RawMessage `json:"other"`
		At    int64           `json:"at"`
	}
	type oldManifest struct {
		V         int                           `json:"v"`
		Layer     string                        `json:"layer"`
		Prefs     map[string]any                `json:"prefs,omitempty"`
		Files     map[string]snapshot.FileEntry `json:"files"`
		Conflicts []oldEntry                    `json:"conflicts,omitempty"`
	}
	head := mfst(map[string]any{"k": "kept"})
	head.Files = map[string]snapshot.FileEntry{}
	head.Decided = []snapshot.ConflictEntry{decidedEntry("k", `"stale"`, 5, 50)}
	raw, err := head.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	var old oldManifest
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	back, err := json.Marshal(old) // the old agent pushes what it decoded
	if err != nil {
		t.Fatal(err)
	}
	m, err := snapshot.ParseManifest(back)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Conflicts) != 0 {
		t.Fatalf("a decided entry became an open conflict after an old agent's round trip: %+v", m.Conflicts)
	}
}

// A decided entry that an early build wrote into the open list (with the marker) is read as decided.
func TestDecidedEntryInTheOpenListIsReadAsDecided(t *testing.T) {
	m := mfst(nil)
	m.Files = map[string]snapshot.FileEntry{}
	m.Conflicts = []snapshot.ConflictEntry{decidedEntry("k", `"x"`, 5, 50), {Kind: "pref", Key: "o", Kept: "local", Other: json.RawMessage("1"), At: 1}}
	raw, _ := m.Marshal()
	got, err := snapshot.ParseManifest(raw)
	if err != nil || len(got.Conflicts) != 1 || got.Conflicts[0].Key != "o" || len(got.Decided) != 1 {
		t.Fatalf("%v %+v %+v", err, got.Conflicts, got.Decided)
	}
}

// A bookmark that both sides changed in two parts, conflicting only in the title (parts=[title]): after "Use other
// side" the decision stores the merged value as the loser, which carries the other side's URL. A stale computer's own
// bookmark has the old URL, so only the title can tell that its value lost.
func TestPartialBookmarkLoserIsRecognisedOnItsParts(t *testing.T) {
	const g = "bmarkAAAAAAA"
	mk := func(title, url string, mod int64) *snapshot.Manifest {
		m := &snapshot.Manifest{V: snapshot.ManifestVersion, Layer: "common", Files: map[string]snapshot.FileEntry{}}
		tr := baseTree()
		n := bm(g, "toolbar_____", 0, title, mod)
		n.URL = url
		tr.Nodes[g] = n
		m.Bookmarks = tr
		return m
	}
	base := mk("Shop", "https://shop.example/", 10_000_000)
	stale := mk("Work", "https://shop.example/", 900_000_000)  // A: title only, newest
	head := mk("Store", "https://store.example/", 100_000_000) // B: title and URL
	// the owner chose "Use other side" for the title: the decided entry stores the merged value at that time
	merged := bm(g, "toolbar_____", 0, "Work", 200_000_000)
	merged.URL = "https://store.example/"
	mb, _ := json.Marshal(merged)
	head.Decided = []snapshot.ConflictEntry{{Kind: "bookmark", Key: g, Kept: "remote", Other: mb, At: 5, Parts: []string{"title"},
		Resolved: 50, ResolvedAction: "keep_other", ResolvedBy: "DESKTOP"}}
	res := runAt(t, newStore(), base, stale, head, Options{})
	if got := res.Manifest.Bookmarks.Nodes[g].Title; got != "Store" {
		t.Fatalf("the stale title won again: %q", got)
	}
	if len(res.New) != 0 || len(res.Manifest.Conflicts) != 0 {
		t.Fatalf("the decided title conflict was recorded again: %+v", res.New)
	}
}

// Carry drops decided entries and twins from the open list it carries, so a fast-forward push heals a head an old
// agent re-opened.
func TestCarryDropsDecidedAndTwinsFromOpenList(t *testing.T) {
	dec := decidedEntry("k", `"x"`, 5, 50)
	reopened := dec
	reopened.Resolved, reopened.ResolvedAction = 0, ""
	if reopened.Kept == "local" {
		reopened.Kept = "remote"
	} else {
		reopened.Kept = "local"
	}
	other := snapshot.ConflictEntry{Kind: "pref", Key: "o", Kept: "local", Other: json.RawMessage(`"y"`), At: 7}
	twin := other
	twin.Kept, twin.At = "remote", 9
	base := mfst(map[string]any{"k": "v"})
	base.Decided = []snapshot.ConflictEntry{dec}
	base.Conflicts = []snapshot.ConflictEntry{reopened, other, twin}
	man := mfst(map[string]any{"k": "v2"})
	Carry(man, base, 100)
	if len(man.Conflicts) != 1 || man.Conflicts[0].Key != "o" {
		t.Fatalf("open list after Carry: %+v", man.Conflicts)
	}
}
