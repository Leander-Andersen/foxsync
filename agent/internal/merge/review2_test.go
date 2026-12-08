package merge

import (
	"encoding/json"
	"fmt"
	"testing"

	"foxsync/internal/snapshot"
)

// The exact scenario: A (browser open) set p=5, B set p=7 later; the head already lists the earlier loss {p, Other 1}.
// A's 5 is a genuinely new losing value: it must be recorded, not taken for a repeat.
func TestANewLosingValueIsRecordedEvenWhenTheHeadListsAnotherLoss(t *testing.T) {
	b := mfst(map[string]any{"p": int64(0)})
	l := mfst(map[string]any{"p": int64(5)})
	r := mfst(map[string]any{"p": int64(7)})
	r.Conflicts = []snapshot.ConflictEntry{{Kind: "pref", Key: "p", Kept: "local", Other: json.RawMessage("1"), At: 5, OtherAt: 50, Auto: true, Rule: "pref"}}
	res := runAt(t, newStore(), b, l, r, Options{LocalAts: map[string]int64{"pref": 100}, RemoteAt: 900})
	if res.Manifest.Prefs["p"] != int64(7) || len(res.New) != 1 || string(res.New[0].Other) != "5" {
		t.Fatalf("%v %+v", res.Manifest.Prefs, res.New)
	}
}

// New entries are dated by the merge, not by the (possibly old) head: an old head must not make them expire at once.
func TestNewEntriesAreDatedNow(t *testing.T) {
	b := mfst(map[string]any{"p": int64(0)})
	l := mfst(map[string]any{"p": int64(1)})
	r := mfst(map[string]any{"p": int64(2)})
	now := int64(1_800_000_000)
	res := runAt(t, newStore(), b, l, r, Options{Now: now, RemoteServerAt: now - 200*24*3600, RemoteAt: now - 200*24*3600})
	if len(res.New) != 1 || res.New[0].At != now {
		t.Fatalf("%+v", res.New)
	}
	if len(res.Manifest.Conflicts) != 1 {
		t.Fatalf("the fresh entry expired at once: %+v", res.Manifest.Conflicts)
	}
}

// A loss listed by the head blocks the local value only while that value is not newer than the loss: choosing the
// value again later is a new change.
func TestADeliberateRechoiceOfALostValueWins(t *testing.T) {
	b := mfst(map[string]any{"p": int64(0)})
	l := mfst(map[string]any{"p": int64(1)})
	r := mfst(map[string]any{"p": int64(2)})
	r.Conflicts = []snapshot.ConflictEntry{{Kind: "pref", Key: "p", Kept: "local", Other: json.RawMessage("1"), At: 5, OtherAt: 100, Auto: true, Rule: "pref"}}
	res := runAt(t, newStore(), b, l, r, Options{LocalAts: map[string]int64{"pref": 500}, RemoteAt: 300})
	if res.Manifest.Prefs["p"] != int64(1) {
		t.Fatalf("a value chosen again on purpose stayed lost: %v", res.Manifest.Prefs)
	}
}

func TestOnlyAutoEntriesOfAutoKindsExpire(t *testing.T) {
	now := int64(1_800_000_000)
	old := now - autoKeepSeconds - 100
	mk := func(key, rule string, auto bool) snapshot.ConflictEntry {
		return snapshot.ConflictEntry{Kind: "pref", Key: key, Kept: "local", Other: json.RawMessage("1"), At: old, Auto: auto, Rule: rule}
	}
	in := []snapshot.ConflictEntry{mk("auto", "pref", true), mk("asked", "pref", false), mk("data", "extension-data", true), mk("older-agent", "", false)}
	out := mergeConflictLists(nil, in, nil, nil, now, now)
	got := map[string]bool{}
	for _, c := range out {
		got[c.Key] = true
	}
	if got["auto"] || !got["asked"] || !got["data"] || !got["older-agent"] {
		t.Fatalf("expiry: %v", got)
	}
}

func TestTheOverallCapNeverDropsTheCurrentMerge(t *testing.T) {
	now := int64(1_800_000_000)
	var fresh, old []snapshot.ConflictEntry
	for i := 0; i < maxConflicts+100; i++ {
		fresh = append(fresh, snapshot.ConflictEntry{Kind: "pref", Key: fmt.Sprint("n", i), Kept: "local", Other: json.RawMessage("1"), At: now, Auto: true, Rule: "pref"})
	}
	for i := 0; i < 20; i++ {
		old = append(old, snapshot.ConflictEntry{Kind: "pref", Key: fmt.Sprint("o", i), Kept: "local", Other: json.RawMessage("1"), At: now - 10, Auto: true, Rule: "pref"})
	}
	out := mergeConflictLists(nil, old, nil, fresh, now, now)
	if len(out) != maxConflicts+100 {
		t.Fatalf("%d entries (want all %d of this merge, no old ones)", len(out), maxConflicts+100)
	}
}

// A local clock that runs ahead must not win: local times count at most up to the server's clock.
func TestLocalTimeIsBoundByTheServersClock(t *testing.T) {
	b := mfst(map[string]any{"p": int64(0)})
	l := mfst(map[string]any{"p": int64(1)})
	r := mfst(map[string]any{"p": int64(2)})
	l.ChangedAt = map[string]int64{"pref:p": 1_700_000_900} // this computer's clock is an hour ahead
	r.ChangedAt = map[string]int64{"pref:p": 1_700_000_500}
	o := Options{Now: 1_700_003_600, ServerNow: 1_700_000_000, RemoteServerAt: 1_700_000_600}
	res := runAt(t, newStore(), b, l, r, o)
	if res.Manifest.Prefs["p"] != int64(2) {
		t.Fatalf("the ahead clock won: %v", res.Manifest.Prefs)
	}
	o.ServerNow = 0
	if res = runAt(t, newStore(), b, l, r, o); res.Manifest.Prefs["p"] != int64(1) {
		t.Fatalf("without the server clock the local time stands: %v", res.Manifest.Prefs)
	}
}
