package merge

import "testing"

// A computer that never synced the layer joins: what the server already has comes first, whatever the clocks say,
// and the joiner's different values are listed (so a fresh install cannot overwrite an established profile).
func TestFirstMergeKeepsWhatTheServerHas(t *testing.T) {
	l := mfst(map[string]any{"p": "joiner", "only.local": "x"})
	r := mfst(map[string]any{"p": "server"})
	l.CreatedAt, r.CreatedAt = 9000, 1000 // the joiner stamps its manifest later
	res := runAt(t, newStore(), nil, l, r, Options{Now: 9000})
	if res.Manifest.Prefs["p"] != "server" || res.Manifest.Prefs["only.local"] != "x" {
		t.Fatalf("%v", res.Manifest.Prefs)
	}
	if len(res.New) != 1 || res.New[0].Kept != "remote" {
		t.Fatalf("%+v", res.New)
	}
}
