package merge

import (
	"strings"
	"testing"

	"foxsync/internal/snapshot"
)

// Two computers each made a container; Firefox gave both the same number. They are two containers, not one.
func TestContainersMadeOnTwoComputersStayApart(t *testing.T) {
	s := newStore()
	doc := func(extra string) string {
		return `{"version":5,"lastUserContextId":6,"identities":[{"userContextId":1,"name":"Personal","color":"blue","icon":"x","public":true}` + extra + `]}`
	}
	made := func(name string) string {
		return `,{"userContextId":6,"name":"` + name + `","color":"red","icon":"x","public":true}`
	}
	mk := func(content string, mt int64) *snapshot.Manifest {
		return &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{"containers.json": s.file(content, mt)}}
	}
	empty := &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{}}
	for name, base := range map[string]*snapshot.Manifest{"synced before": mk(doc(""), 1), "first link": empty} {
		res := runAt(t, s, base, mk(doc(made("Work")), 5), mk(doc(made("Shop")), 6), Options{})
		raw, _ := s.Get(res.Manifest.Files["containers.json"].Chunks[0])
		if !strings.Contains(string(raw), `"Work"`) || !strings.Contains(string(raw), `"Shop"`) {
			t.Errorf("%s: a container is gone: %s\nentries: %+v", name, raw, res.New)
		}
	}
}
