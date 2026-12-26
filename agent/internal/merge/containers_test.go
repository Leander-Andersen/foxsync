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

// ctDoc builds a containers.json from "number:name" or "number:name/id" entries.
func ctDoc(pairs ...string) string {
	var ids []string
	last := int64(0)
	for _, p := range pairs {
		n, name, _ := strings.Cut(p, ":")
		name, id, has := strings.Cut(name, "/")
		if has {
			id = `,"foxsyncId":"` + id + `"`
		}
		ids = append(ids, `{"userContextId":`+n+`,"name":"`+name+`","color":"red","icon":"x","public":true`+id+`}`)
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
		{"rename stays a rename", []string{"6:Work/a"}, []string{"6:Job/a"}, []string{"6:Work/a"}, "6:Job", nil},
		{"one container, other numbers", nil, []string{"6:Work/a"}, []string{"7:Work/a"}, "7:Work", map[int64]int64{6: 7}},
		{"two of one name", nil, []string{"6:Work/a"}, []string{"6:Work/b"}, "6:Work 7:Work", map[int64]int64{6: 7}},
		{"different containers", nil, []string{"6:Work/a"}, []string{"6:Shop/b"}, "6:Shop 7:Work", map[int64]int64{6: 7}},
		{"swap", nil, []string{"6:Work/a", "7:Shop/b"}, []string{"6:Shop/b", "7:Work/a"}, "6:Shop 7:Work", map[int64]int64{6: 7, 7: 6}},
		{"two news on both", []string{"1:Home"}, []string{"1:Home", "6:Work/a", "7:Bank/b"}, []string{"1:Home", "6:Shop/c", "7:Food/d"}, "1:Home 6:Shop 7:Food 8:Work 9:Bank", map[int64]int64{6: 8, 7: 9}},
		{"reserved numbers stay", nil, []string{reserved, "6:Work/a"}, []string{"4294967295:hidden", "6:Shop/b"}, "6:Shop 7:Work 4294967295:hidden", map[int64]int64{6: 7}},
		{"made again after a deletion elsewhere", []string{"6:Old/a"}, []string{"6:Old/a", "7:Work/b"}, []string{"7:Shop/c"}, "7:Shop 8:Work", map[int64]int64{7: 8}},
		{"an older version's, never stamped", []string{"6:Work"}, []string{"6:Work"}, []string{"6:Job"}, "6:Job", nil},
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

// The record is one-to-one in both directions: a number that is taken in the other column gets a fresh one.
func TestContainerRecord(t *testing.T) {
	var r Record
	r.Above(7)
	r.Renumbered(map[int64]int64{6: 8})
	if r.Synced(6) != 8 {
		t.Fatal(r.Slots)
	}
	if got := r.Synced(8); got == 8 || got == 6 || r.Synced(8) != got {
		t.Fatalf("a container made here under 8 is synced as %d", got)
	}
	unused := func(int64) bool { return true }
	if got := r.Local(6, unused); got == 6 || r.Synced(got) != 6 {
		t.Fatalf("the synced 6 is %d here", got)
	}
	if got := r.Local(20, unused); got != 20 {
		t.Fatalf("a number never used here: %d", got)
	}
	if got := r.Local(21, func(int64) bool { return false }); got <= 21 {
		t.Fatalf("a number with data of something else: %d", got)
	}
	seen := map[int64]bool{}
	for _, s := range r.Slots {
		if seen[s.Synced] {
			t.Fatalf("not one-to-one: %d twice", s.Synced)
		}
		seen[s.Synced] = true
	}
	const hidden = 4294967295
	if r.Synced(hidden) != hidden || r.Local(hidden, unused) != hidden {
		t.Fatal("a reserved number is translated")
	}
}

// An older version merges by number: a name it changes under an id is a second container, and the first keeps its name.
func TestContainersNameChangedByAnOlderVersion(t *testing.T) {
	d, _ := ParseContainers([]byte(ctDoc("6:Shop")))
	d.SetID(6, "abc")
	s := strings.Replace(string(d.Marshal()), `"name":"Shop"`, `"name":"Work"`, 1)
	d, _ = ParseContainers([]byte(s))
	d.Identify(nil, true)
	if d.ID(6) != "abc" || d.name(6) != "n:Shop" || d.name(7) != "n:Work" || !Weak(d.ID(7)) {
		t.Fatalf("%s", d.Marshal())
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
			d.ids[n] = []byte(fmt.Sprintf(`{"userContextId":%d,"name":"c%d","foxsyncId":"i%d"}`, n, made, made))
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

// An older version dropped the ids: the made-up one gives way to the one a computer gave, and it stays one container.
func TestContainersMadeUpIDGivesWay(t *testing.T) {
	got, _ := ctMerge(t, newStore(), "", ctDoc("6:Work"), ctDoc("6:Work/a"))
	if l := ctList(t, got); l != "6:Work" || !strings.Contains(got, `"foxsyncId":"a"`) {
		t.Errorf("got %s: %s", l, got)
	}
}
