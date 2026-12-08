package merge

import (
	"testing"

	"foxsync/internal/snapshot"
)

// The time of a change is when the computer that made it last changed the file, not when it got around to
// uploading it: the remote head is newer but its change is older.
func TestChangeTimesComeFromTheManifests(t *testing.T) {
	b := mfst(map[string]any{"p": int64(0)})
	l := mfst(map[string]any{"p": int64(1)})
	r := mfst(map[string]any{"p": int64(2)})
	l.ChangedAt = map[string]int64{"pref": 5000}
	r.ChangedAt = map[string]int64{"pref": 4000}
	res := runAt(t, newStore(), b, l, r, Options{RemoteAt: 9000}) // uploaded late, changed early
	if res.Manifest.Prefs["p"] != int64(1) || res.New[0].Kept != "local" {
		t.Fatalf("%v %+v", res.Manifest.Prefs, res.New)
	}
	if res.Manifest.ChangedAt["pref"] != 5000 {
		t.Fatalf("merged change time %v", res.Manifest.ChangedAt)
	}
	l.ChangedAt["pref"], r.ChangedAt["pref"] = 4000, 5000
	res = runAt(t, newStore(), b, l, r, Options{})
	if res.Manifest.Prefs["p"] != int64(2) || res.New[0].Kept != "remote" {
		t.Fatalf("%v %+v", res.Manifest.Prefs, res.New)
	}
}

func TestChangeTimesAreNotContent(t *testing.T) {
	a := mfst(map[string]any{"p": int64(1)})
	a.ChangedAt = map[string]int64{"pref": 1}
	b := mfst(map[string]any{"p": int64(1)})
	b.ChangedAt = map[string]int64{"pref": 2}
	ra, _ := a.Marshal()
	rb, _ := b.Marshal()
	if string(snapshot.Canonical(ra)) != string(snapshot.Canonical(rb)) {
		t.Fatal("a different change time made the manifests differ")
	}
}
