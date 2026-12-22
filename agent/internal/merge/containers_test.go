package merge

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strconv"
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

// ctDoc builds a containers.json from "number:name" pairs.
func ctDoc(pairs ...string) string {
	var ids []string
	last := int64(0)
	for _, p := range pairs {
		n, name, _ := strings.Cut(p, ":")
		ids = append(ids, `{"userContextId":`+n+`,"name":"`+name+`","color":"red","icon":"x","public":true}`)
		if v, _ := strconv.ParseInt(n, 10, 64); v > last && v < 4294967000 {
			last = v
		}
	}
	return fmt.Sprintf(`{"version":5,"lastUserContextId":%d,"identities":[%s]}`, last, strings.Join(ids, ","))
}

// ctList is the inverse: "number:name" in number order.
func ctList(t *testing.T, doc string) string {
	t.Helper()
	d, err := ParseContainers([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, id := range slices.Sorted(maps.Keys(d.ids)) {
		out = append(out, fmt.Sprintf("%d:%s", id, strings.TrimPrefix(d.name(id), "n:")))
	}
	return strings.Join(out, " ")
}

func ctMerge(t *testing.T, s *memStore, base, local, remote string) (string, map[int64]int64) {
	t.Helper()
	mk := func(content string, mt int64) *snapshot.Manifest {
		m := &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{}}
		if content != "" {
			m.Files["containers.json"] = s.file(content, mt)
		}
		return m
	}
	res := runAt(t, s, mk(base, 1), mk(local, 5), mk(remote, 6), Options{})
	var raw []byte
	for _, c := range res.Manifest.Files["containers.json"].Chunks {
		b, _ := s.Get(c)
		if b == nil {
			b = res.NewBlobs[c]
		}
		raw = append(raw, b...)
	}
	return string(raw), res.Renumber
}

func TestContainerIdentity(t *testing.T) {
	const reserved = "4294967295:hidden"
	for _, c := range []struct {
		name                string
		base, local, remote []string
		want                string
		ren                 map[int64]int64
	}{
		{"rename stays a rename", []string{"6:Work"}, []string{"6:Job"}, []string{"6:Work"}, "6:Job", nil},
		{"same new name, same number", nil, []string{"6:Work"}, []string{"6:Work"}, "6:Work", nil},
		{"same new name, other number", nil, []string{"6:Work"}, []string{"7:Work"}, "7:Work", map[int64]int64{6: 7}},
		{"different names", nil, []string{"6:Work"}, []string{"6:Shop"}, "6:Shop 7:Work", map[int64]int64{6: 7}},
		{"swap", nil, []string{"6:Work", "7:Shop"}, []string{"6:Shop", "7:Work"}, "6:Shop 7:Work", map[int64]int64{6: 7, 7: 6}},
		{"chain", nil, []string{"6:Work", "7:Bank"}, []string{"6:Shop", "7:Work"}, "6:Shop 7:Work 8:Bank", map[int64]int64{6: 7, 7: 8}},
		{"two news on both", []string{"1:Home"}, []string{"1:Home", "6:Work", "7:Bank"}, []string{"1:Home", "6:Shop", "7:Food"}, "1:Home 6:Shop 7:Food 8:Work 9:Bank", map[int64]int64{6: 8, 7: 9}},
		{"6 is not 60", nil, []string{"6:Work", "60:Bank"}, []string{"6:Shop", "60:Bank"}, "6:Shop 60:Bank 61:Work", map[int64]int64{6: 61}},
		{"reserved numbers stay", nil, []string{reserved, "6:Work"}, []string{"4294967295:other", "6:Shop"}, "6:Shop 7:Work 4294967295:other", map[int64]int64{6: 7}},
		{"two of one name locally", nil, []string{"6:Work", "7:Work"}, []string{"8:Work"}, "8:Work 9:Work 10:Work", map[int64]int64{6: 9, 7: 10}},
		{"made again after a deletion elsewhere", []string{"6:Old"}, []string{"6:Old", "7:Work"}, []string{"7:Shop"}, "7:Shop 8:Work", map[int64]int64{7: 8}},
	} {
		base := ""
		if c.base != nil {
			base = ctDoc(c.base...)
		}
		got, ren := ctMerge(t, newStore(), base, ctDoc(c.local...), ctDoc(c.remote...))
		if l := ctList(t, got); l != c.want {
			t.Errorf("%s: got %s, want %s", c.name, l, c.want)
		}
		if !maps.Equal(ren, c.ren) {
			t.Errorf("%s: renumber %v, want %v", c.name, ren, c.ren)
		}
	}
}

// The map is one-to-one in both directions: a number that is taken in the other column gets a fresh one.
func TestNumberMap(t *testing.T) {
	var n NumberMap
	n.Above(7)
	n.Renumbered(map[int64]int64{6: 8})
	if !maps.Equal(n.Map, map[int64]int64{6: 8}) {
		t.Fatal(n.Map)
	}
	if got := n.Synced(8); got == 8 || got == 6 || n.Synced(8) != got {
		t.Fatalf("a container made here under 8 is synced as %d", got)
	}
	unused := func(int64) bool { return true }
	if got := n.Local(6, unused); got == 6 || n.Synced(got) != 6 {
		t.Fatalf("the synced 6 is %d here: %v", got, n.Map)
	}
	if got := n.Local(20, unused); got != 20 {
		t.Fatalf("a number never used here: %d", got)
	}
	if got := n.Local(21, func(int64) bool { return false }); got <= 21 {
		t.Fatalf("a number with data of something else: %d", got)
	}
	seen := map[int64]bool{}
	for _, s := range n.Map {
		if seen[s] {
			t.Fatalf("not one-to-one: %v", n.Map)
		}
		seen[s] = true
	}
	const hidden = 4294967295
	if n.Synced(hidden) != hidden || n.Local(hidden, unused) != hidden {
		t.Fatal("a reserved number is translated")
	}
}

// An edited default container is the same one as the default on the other computer (numbers 1-4).
func TestContainersEditedDefault(t *testing.T) {
	local := `{"version":5,"lastUserContextId":5,"identities":[{"userContextId":1,"name":"Me","color":"red"}]}`
	remote := `{"version":5,"lastUserContextId":5,"identities":[{"userContextId":1,"l10nId":"user-context-personal","color":"blue"}]}`
	l, _ := ParseContainers([]byte(local))
	r, _ := ParseContainers([]byte(remote))
	if ren := SameContainers(nil, 0, l, r); len(ren) != 0 {
		t.Fatalf("the edited default is doubled: %v", ren)
	}
}

// Computers make containers again and again, merging against what they saw last: every container survives, under one
// number, and all end with the same file.
func TestContainersConverge(t *testing.T) {
	for seed := range 30 {
		r := rand.New(rand.NewSource(int64(seed)))
		s := newStore()
		head := ctDoc("1:Home")
		disk := [3]string{head, head, head}
		base := disk
		made := 0
		sync := func(i int) {
			merged, _ := ctMerge(t, s, base[i], disk[i], head)
			head, disk[i], base[i] = merged, merged, merged
		}
		for range 40 {
			i := r.Intn(3)
			if r.Intn(2) == 0 {
				sync(i)
				continue
			}
			d, _ := ParseContainers([]byte(disk[i]))
			n := max(d.Ceiling(), 5) + 1
			made++
			d.ids[n] = []byte(fmt.Sprintf(`{"userContextId":%d,"name":"c%d"}`, n, made))
			d.order = append(d.order, n)
			disk[i] = string(d.Marshal())
		}
		for _, i := range []int{0, 1, 2, 0, 1, 2} {
			sync(i)
		}
		for i := range disk {
			if canonJSON([]byte(disk[i])) != canonJSON([]byte(head)) {
				t.Fatalf("seed %d: computer %d has %s, head %s", seed, i, ctList(t, disk[i]), ctList(t, head))
			}
		}
		for n := 1; n <= made; n++ {
			if c := strings.Count(ctList(t, head)+" ", fmt.Sprintf(":c%d ", n)); c != 1 {
				t.Fatalf("seed %d: container c%d is there %d times: %s", seed, n, c, ctList(t, head))
			}
		}
	}
}
