package merge

import (
	"encoding/json"
	"testing"

	"foxsync/internal/snapshot"
)

func decidedEntry(key, other string, at, resolved int64) snapshot.ConflictEntry {
	return snapshot.ConflictEntry{Kind: "pref", Key: key, Kept: "remote", Other: json.RawMessage(other), At: at,
		Rule: "pref", Auto: true, Resolved: resolved, ResolvedAction: "keep_current", ResolvedBy: "DESKTOP"}
}

// A decision of the owner stays in the list and still tells the merge that the value lost: a computer that stages the
// losing value again must neither win with it nor record the conflict again.
func TestDecidedEntryRecognisesTheStaleLosingValue(t *testing.T) {
	b := mfst(map[string]any{"k": "orig"})
	l := mfst(map[string]any{"k": "stale"}) // the computer that never applied the resolution
	r := mfst(map[string]any{"k": "kept"})
	l.ChangedAt = map[string]int64{"pref:k": 900} // newer than the head's value: it would win without the marker
	r.ChangedAt = map[string]int64{"pref:k": 100}
	r.Conflicts = []snapshot.ConflictEntry{decidedEntry("k", `"stale"`, 5, 50)}
	res := runAt(t, newStore(), b, l, r, Options{})
	if res.Manifest.Prefs["k"] != "kept" {
		t.Fatalf("the resolved loser won again: %v", res.Manifest.Prefs)
	}
	if len(res.New) != 0 {
		t.Fatalf("the resolved conflict was recorded again: %+v", res.New)
	}
	if len(res.Manifest.Conflicts) != 1 || !res.Manifest.Conflicts[0].Decided() {
		t.Fatalf("the decision must stay in the list: %+v", res.Manifest.Conflicts)
	}
}

// An entry that was open on one computer and decided on another is decided afterwards, whichever side carries which.
func TestDecidedEntryIsNeverResurrectedAsOpen(t *testing.T) {
	open := decidedEntry("k", `"x"`, 5, 0)
	dec := decidedEntry("k", `"x"`, 5, 50)
	b := mfst(map[string]any{"k": "orig"})
	b.Conflicts = []snapshot.ConflictEntry{open}
	for name, c := range map[string][2][]snapshot.ConflictEntry{
		"remote decided": {{open}, {dec}},
		"local decided":  {{dec}, {open}},
	} {
		l := mfst(map[string]any{"k": "orig"})
		r := mfst(map[string]any{"k": "orig"})
		l.Conflicts, r.Conflicts = c[0], c[1]
		res := runAt(t, newStore(), b, l, r, Options{})
		if len(res.Manifest.Conflicts) != 1 || !res.Manifest.Conflicts[0].Decided() || res.Manifest.Conflicts[0].ResolvedBy != "DESKTOP" {
			t.Fatalf("%s: %+v", name, res.Manifest.Conflicts)
		}
	}
}

// Decided entries expire by age like automatic ones (from the day of the decision), but never when they belong to the
// merge in hand, and never while this computer's clock is not plausible.
func TestDecidedEntriesExpireByAge(t *testing.T) {
	now := int64(200 * 24 * 3600)
	old := decidedEntry("old", `"a"`, 1, now-91*24*3600)
	young := decidedEntry("young", `"b"`, 1, now-10*24*3600)
	got := mergeConflictLists(nil, []snapshot.ConflictEntry{old, young}, nil, nil, now, now)
	if len(got) != 1 || got[0].Key != "young" {
		t.Fatalf("expiry: %+v", got)
	}
	got = mergeConflictLists(nil, []snapshot.ConflictEntry{old}, nil, nil, now, now-30*24*3600) // clock ahead of the server
	if len(got) != 1 {
		t.Fatalf("an implausible clock must not drop entries: %+v", got)
	}
	got = mergeConflictLists(nil, nil, nil, []snapshot.ConflictEntry{old}, now, now)
	if len(got) != 1 {
		t.Fatalf("an entry of the merge in hand is never dropped: %+v", got)
	}
}

// A 0.10.x agent parses the new fields as unknown and shows the entry as an ordinary one (tested with the struct a
// 0.10 agent has: the three fields are simply not there).
func TestDecidedEntryParsesWithoutTheNewFields(t *testing.T) {
	type oldEntry struct {
		Kind  string          `json:"kind"`
		Key   string          `json:"key"`
		Kept  string          `json:"kept"`
		Other json.RawMessage `json:"other"`
		At    int64           `json:"at"`
	}
	b, _ := json.Marshal(decidedEntry("k", `"x"`, 5, 50))
	var o oldEntry
	if err := json.Unmarshal(b, &o); err != nil || o.Key != "k" || o.Kept != "remote" {
		t.Fatalf("%v %+v", err, o)
	}
}
