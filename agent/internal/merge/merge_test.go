package merge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"sort"
	"testing"

	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

type memStore struct{ m map[string][]byte }

func newStore() *memStore { return &memStore{m: map[string][]byte{}} }
func (s *memStore) ID(pt []byte) string {
	h := sha256.Sum256(pt)
	return hex.EncodeToString(h[:])
}
func (s *memStore) Get(id string) ([]byte, error) {
	if b, ok := s.m[id]; ok {
		return b, nil
	}
	return nil, fmt.Errorf("no blob %s", id[:8])
}
func (s *memStore) file(content string, mtime int64) snapshot.FileEntry {
	id := s.ID([]byte(content))
	s.m[id] = []byte(content)
	return snapshot.FileEntry{Mode: 0o644, MTime: mtime, Size: int64(len(content)), Chunks: []string{id}}
}

func diffAt(got, want string) string {
	i := 0
	for i < len(got) && i < len(want) && got[i] == want[i] {
		i++
	}
	return fmt.Sprintf("at %d\n got ...%s\nwant ...%s", i, got[max(0, i-80):min(len(got), i+160)], want[max(0, i-80):min(len(want), i+160)])
}

func opts(s *memStore) Options { return Options{Store: s, Now: 1_700_000_000} }

// content is the manifest without the audit trail and without mtimes of equal files.
func content(m *snapshot.Manifest) string {
	c := *m
	c.Conflicts = nil
	if c.Bookmarks != nil { // deletion tombstones are bookkeeping, checked in their own test
		bk := *c.Bookmarks
		bk.Tombstones = nil
		c.Bookmarks = &bk
	}
	// mtime of an unchanged file is cosmetic (the merge keeps the newer of two equal files)
	c.Files = map[string]snapshot.FileEntry{}
	for k, f := range m.Files {
		f.MTime = 0
		c.Files[k] = f
	}
	b, _ := json.Marshal(&c)
	return string(b)
}

func run(t *testing.T, s *memStore, b, l, r *snapshot.Manifest) *Result {
	t.Helper()
	res, err := Merge(b, l, r, opts(s))
	if err != nil {
		t.Fatal(err)
	}
	for id, pt := range res.NewBlobs {
		s.m[id] = pt
	}
	return res
}

func bm(guid, parent string, idx int, title string, mod int64) places.Node {
	return places.Node{Parent: parent, Type: places.TypeBookmark, Index: idx, Title: title, URL: "https://" + guid + ".example/", Added: 1, Modified: mod}
}

func baseTree() *places.Tree {
	t := &places.Tree{Nodes: map[string]places.Node{}}
	for i, g := range []string{"menu________", "toolbar_____", "unfiled_____", "mobile______"} {
		t.Nodes[g] = places.Node{Parent: "root________", Type: places.TypeFolder, Index: i}
	}
	t.Nodes["root________"] = places.Node{Type: places.TypeFolder}
	return t
}

func cloneTree(t *places.Tree) *places.Tree {
	c := &places.Tree{Nodes: map[string]places.Node{}}
	for k, v := range t.Nodes {
		c.Nodes[k] = v
	}
	if t.Tombstones != nil {
		c.Tombstones = map[string]int64{}
		for k, v := range t.Tombstones {
			c.Tombstones[k] = v
		}
	}
	return c
}

func randManifest(rng *rand.Rand, s *memStore) *snapshot.Manifest {
	m := &snapshot.Manifest{V: 1, Layer: "common", Prefs: map[string]any{}, Files: map[string]snapshot.FileEntry{}}
	for i := 0; i < 6; i++ {
		if rng.Intn(4) > 0 {
			m.Prefs[fmt.Sprintf("p.%d", i)] = int64(rng.Intn(5))
		}
		if rng.Intn(3) > 0 {
			m.Files[fmt.Sprintf("f%d.txt", i)] = s.file(fmt.Sprintf("c%d", rng.Intn(5)), int64(100+rng.Intn(50)))
		}
	}
	t := baseTree()
	for i := 0; i < 5; i++ {
		g := fmt.Sprintf("bmark%07d", i)
		if rng.Intn(3) > 0 {
			t.Nodes[g] = bm(g, "toolbar_____", i, fmt.Sprintf("t%d", rng.Intn(3)), int64(10+rng.Intn(5)))
		}
	}
	m.Bookmarks = t
	m.Extensions = map[string]*snapshot.ExtRecord{}
	for i := 0; i < 3; i++ {
		if rng.Intn(2) == 0 {
			id := fmt.Sprintf("e%d@x", i)
			m.Extensions[id] = &snapshot.ExtRecord{Entry: map[string]json.RawMessage{"version": json.RawMessage(fmt.Sprintf(`"%d"`, rng.Intn(3)))}, XPI: ptr(s.file(fmt.Sprintf("xpi%d", rng.Intn(3)), 5))}
		}
	}
	// make bookmark indexes dense
	fixTree(m.Bookmarks)
	return m
}

func ptr[T any](v T) *T { return &v }

func TestPropertyIdentities(t *testing.T) {
	for seed := int64(0); seed < 200; seed++ {
		rng := rand.New(rand.NewSource(seed))
		s := newStore()
		b, x, r := randManifest(rng, s), randManifest(rng, s), randManifest(rng, s)
		// merge(b,x,x) = x
		if got, want := content(run(t, s, b, x, x).Manifest), content(canon(x)); got != want {
			t.Fatalf("seed %d: merge(b,x,x) != x %s", seed, diffAt(got, want))
		}
		// merge(b,b,r) = r
		if got, want := content(run(t, s, b, b, r).Manifest), content(canon(r)); got != want {
			i := 0
			for i < len(got) && i < len(want) && got[i] == want[i] {
				i++
			}
			t.Fatalf("seed %d: merge(b,b,r) != r at %d\n got ...%s\nwant ...%s", seed, i, got[max(0, i-80):min(len(got), i+120)], want[max(0, i-80):min(len(want), i+120)])
		}
		// merge(b,l,b) = l
		if got, want := content(run(t, s, b, x, b).Manifest), content(canon(x)); got != want {
			t.Fatalf("seed %d: merge(b,l,b) != l %s", seed, diffAt(got, want))
		}
		// no conflicts recorded in the identities
		if n := len(run(t, s, b, x, x).Manifest.Conflicts); n != 0 {
			t.Fatalf("seed %d: %d conflicts for identical sides", seed, n)
		}
	}
}

// canon: what Merge produces for a manifest that needs no merging (empty collections become nil,
// tombstones nil).
func canon(m *snapshot.Manifest) *snapshot.Manifest {
	c := *m
	if len(c.Prefs) == 0 {
		c.Prefs = nil
	}
	if len(c.Extensions) == 0 {
		c.Extensions = nil
	}
	return &c
}

func TestNonConflictingChangesCommute(t *testing.T) {
	for seed := int64(0); seed < 200; seed++ {
		rng := rand.New(rand.NewSource(seed))
		s := newStore()
		b := randManifest(rng, s)
		l, r := clone(b), clone(b)
		// local edits the even-numbered keys, remote the odd ones: disjoint
		for i := 0; i < 6; i++ {
			side := l
			if i%2 == 1 {
				side = r
			}
			switch rng.Intn(3) {
			case 0:
				side.Prefs[fmt.Sprintf("p.%d", i)] = int64(100 + i)
			case 1:
				side.Files[fmt.Sprintf("f%d.txt", i)] = s.file(fmt.Sprintf("new-%d-%d", seed, i), 999)
			case 2:
				delete(side.Prefs, fmt.Sprintf("p.%d", i))
			}
		}
		g := fmt.Sprintf("bmark%07d", 0)
		if n, ok := l.Bookmarks.Nodes[g]; ok {
			n.Title = "local title"
			n.Modified = 77
			l.Bookmarks.Nodes[g] = n
		}
		g2 := fmt.Sprintf("bmark%07d", 1)
		if n, ok := r.Bookmarks.Nodes[g2]; ok {
			n.Title = "remote title"
			n.Modified = 78
			r.Bookmarks.Nodes[g2] = n
		}
		lr := run(t, s, b, l, r)
		rl := run(t, s, b, r, l)
		if content(lr.Manifest) != content(rl.Manifest) {
			t.Fatalf("seed %d: merge does not commute\n lr %s\n rl %s", seed, content(lr.Manifest), content(rl.Manifest))
		}
		if len(lr.Manifest.Conflicts) != 0 {
			t.Fatalf("seed %d: unexpected conflicts %v", seed, lr.Manifest.Conflicts)
		}
	}
}

func clone(m *snapshot.Manifest) *snapshot.Manifest {
	b, _ := json.Marshal(m)
	var c snapshot.Manifest
	json.Unmarshal(b, &c)
	// json round trip turns ints into float64 in Prefs; renormalise
	for k, v := range c.Prefs {
		if f, ok := v.(float64); ok {
			c.Prefs[k] = int64(f)
		}
	}
	if c.Prefs == nil {
		c.Prefs = map[string]any{}
	}
	if c.Files == nil {
		c.Files = map[string]snapshot.FileEntry{}
	}
	return &c
}

// A device that was offline while the remote moved on N commits only wins the fields it changed.
func TestStaleDeviceOnlyWinsItsOwnChanges(t *testing.T) {
	for seed := int64(0); seed < 100; seed++ {
		rng := rand.New(rand.NewSource(seed))
		s := newStore()
		base := randManifest(rng, s)
		for i := 0; i < 6; i++ {
			base.Prefs[fmt.Sprintf("p.%d", i)] = int64(0)
			base.Files[fmt.Sprintf("f%d.txt", i)] = s.file("base", 1)
		}
		remote := clone(base)
		touchedRemote := map[int]bool{}
		for c := 0; c < 3+rng.Intn(4); c++ { // N remote commits
			i := rng.Intn(6)
			touchedRemote[i] = true
			remote.Prefs[fmt.Sprintf("p.%d", i)] = int64(1000 + c)
			remote.Files[fmt.Sprintf("f%d.txt", i)] = s.file(fmt.Sprintf("remote-%d", c), int64(200+c))
		}
		local := clone(base) // stale: knows none of that
		changedLocal := map[int]bool{}
		for k := 0; k < 3; k++ {
			i := rng.Intn(6)
			changedLocal[i] = true
			local.Prefs[fmt.Sprintf("p.%d", i)] = int64(-1)
			local.Files[fmt.Sprintf("f%d.txt", i)] = s.file("local", 50) // older mtime than remote's
		}
		res := run(t, s, base, local, remote)
		for i := 0; i < 6; i++ {
			p, f := fmt.Sprintf("p.%d", i), fmt.Sprintf("f%d.txt", i)
			gotP := res.Manifest.Prefs[p]
			gotF, _ := s.Get(res.Manifest.Files[f].Chunks[0])
			switch {
			case changedLocal[i] && !touchedRemote[i]:
				if gotP != int64(-1) || string(gotF) != "local" {
					t.Fatalf("seed %d key %d: local-only change lost (%v %s)", seed, i, gotP, gotF)
				}
			case touchedRemote[i] && !changedLocal[i]:
				if gotP == int64(0) || gotP == int64(-1) || string(gotF) == "base" || string(gotF) == "local" {
					t.Fatalf("seed %d key %d: remote change lost (%v %s)", seed, i, gotP, gotF)
				}
			case !touchedRemote[i] && !changedLocal[i]:
				if gotP != int64(0) || string(gotF) != "base" {
					t.Fatalf("seed %d key %d: untouched key changed (%v %s)", seed, i, gotP, gotF)
				}
			default: // both: later mtime (remote) wins the file, pref goes to the pusher; both recorded
				if string(gotF) == "local" || string(gotF) == "base" {
					t.Fatalf("seed %d key %d: stale file beat a newer remote file", seed, i)
				}
				found := 0
				for _, c := range res.Manifest.Conflicts {
					if c.Key == p || c.Key == f {
						found++
					}
				}
				if found != 2 {
					t.Fatalf("seed %d key %d: want 2 conflict entries, got %d", seed, i, found)
				}
			}
		}
	}
}

func TestPrefConflictRecorded(t *testing.T) {
	s := newStore()
	b := &snapshot.Manifest{V: 1, Layer: "common", Prefs: map[string]any{"same": int64(0), "a": int64(0), "b": int64(0)}}
	l := &snapshot.Manifest{V: 1, Layer: "common", Prefs: map[string]any{"same": int64(2), "a": int64(1), "b": int64(0), "newl": "x"}}
	r := &snapshot.Manifest{V: 1, Layer: "common", Prefs: map[string]any{"same": int64(3), "a": int64(0), "b": int64(5)}}
	res := run(t, s, b, l, r)
	m := res.Manifest
	if m.Prefs["a"] != int64(1) || m.Prefs["b"] != int64(5) || m.Prefs["same"] != int64(2) || m.Prefs["newl"] != "x" {
		t.Fatalf("prefs %v", m.Prefs)
	}
	if len(m.Conflicts) != 1 || m.Conflicts[0].Kind != "pref" || m.Conflicts[0].Key != "same" || m.Conflicts[0].Kept != "local" || string(m.Conflicts[0].Other) != "3" || m.Conflicts[0].At == 0 {
		t.Fatalf("conflicts %+v", m.Conflicts)
	}
}

func TestBookmarkAddedOnBothAndDeletes(t *testing.T) {
	s := newStore()
	b := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: baseTree()}
	b.Bookmarks.Nodes["old_________"] = bm("old_________", "toolbar_____", 0, "old", 5)
	b.Bookmarks.Nodes["del_________"] = bm("del_________", "toolbar_____", 1, "del", 5)
	l := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	r := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	l.Bookmarks.Nodes["onlylocal___"] = bm("onlylocal___", "toolbar_____", 2, "L", 9)
	r.Bookmarks.Nodes["onlyremote__"] = bm("onlyremote__", "toolbar_____", 2, "R", 9)
	delete(l.Bookmarks.Nodes, "del_________") // deleted locally, untouched remotely
	n := r.Bookmarks.Nodes["old_________"]
	n.Title = "renamed remotely"
	n.Modified = 50
	r.Bookmarks.Nodes["old_________"] = n
	res := run(t, s, b, l, r)
	got := res.Manifest.Bookmarks
	for _, g := range []string{"onlylocal___", "onlyremote__"} {
		if _, ok := got.Nodes[g]; !ok {
			t.Fatalf("%s lost", g)
		}
	}
	if _, ok := got.Nodes["del_________"]; ok {
		t.Fatal("deleted bookmark came back")
	}
	if got.Tombstones["del_________"] == 0 {
		t.Fatal("no tombstone for the deleted bookmark")
	}
	if got.Nodes["old_________"].Title != "renamed remotely" {
		t.Fatal("remote rename lost")
	}
	if a, b := got.Nodes["onlylocal___"].Index, got.Nodes["onlyremote__"].Index; a == b {
		t.Fatalf("colliding positions %d %d", a, b)
	}
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}
	// both changed the same bookmark: later lastModified wins, loser recorded
	l2 := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	r2 := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	ln := l2.Bookmarks.Nodes["old_________"]
	ln.Title, ln.Modified = "L title", 100
	l2.Bookmarks.Nodes["old_________"] = ln
	rn := r2.Bookmarks.Nodes["old_________"]
	rn.Title, rn.Modified = "R title", 200
	r2.Bookmarks.Nodes["old_________"] = rn
	res = run(t, s, b, l2, r2)
	if res.Manifest.Bookmarks.Nodes["old_________"].Title != "R title" || len(res.Manifest.Conflicts) != 1 || res.Manifest.Conflicts[0].Kept != "remote" {
		t.Fatalf("%+v %+v", res.Manifest.Bookmarks.Nodes["old_________"], res.Manifest.Conflicts)
	}
	// a bookmark added into a folder the other side deleted is re-parented, not lost
	b3 := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: baseTree()}
	b3.Bookmarks.Nodes["folder000000"] = places.Node{Parent: "toolbar_____", Type: places.TypeFolder, Title: "F", Modified: 1}
	l3 := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b3.Bookmarks)}
	r3 := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b3.Bookmarks)}
	l3.Bookmarks.Nodes["child0000000"] = bm("child0000000", "folder000000", 0, "c", 5)
	delete(r3.Bookmarks.Nodes, "folder000000")
	res = run(t, s, b3, l3, r3)
	if c, ok := res.Manifest.Bookmarks.Nodes["child0000000"]; !ok || c.Parent == "folder000000" {
		t.Fatalf("child %+v ok=%v", c, ok)
	}
	if err := res.Manifest.Bookmarks.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestKeyedJSONAndOpaqueFiles(t *testing.T) {
	s := newStore()
	cont := func(ids ...string) string {
		out := `{"version":6,"lastUserContextId":4,"identities":[`
		for i, id := range ids {
			if i > 0 {
				out += ","
			}
			out += id
		}
		return out + `]}`
	}
	idn := func(n int, name string) string {
		return fmt.Sprintf(`{"userContextId":%d,"public":true,"icon":"x","color":"blue","name":%q}`, n, name)
	}
	b := &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{
		"containers.json": s.file(cont(idn(1, "a"), idn(2, "b")), 10),
		"opaque.css":      s.file("base", 10),
		"keep.css":        s.file("keep", 10),
	}}
	l := clone(b)
	r := clone(b)
	l.Files["containers.json"] = s.file(cont(idn(1, "a"), idn(2, "b"), idn(5, "new-local")), 30)
	r.Files["containers.json"] = s.file(cont(idn(1, "a"), idn(2, "renamed-remote")), 20)
	l.Files["opaque.css"] = s.file("local", 40)
	r.Files["opaque.css"] = s.file("remote", 50)
	res := run(t, s, b, l, r)
	raw, _ := s.Get(res.Manifest.Files["containers.json"].Chunks[0])
	var doc struct {
		Last int
		Ids  []struct {
			ID   int `json:"userContextId"`
			Name string
		} `json:"identities"`
	}
	json.Unmarshal(raw, &doc)
	var names []string
	for _, i := range doc.Ids {
		names = append(names, fmt.Sprintf("%d:%s", i.ID, i.Name))
	}
	sort.Strings(names)
	if fmt.Sprint(names) != "[1:a 2:renamed-remote 5:new-local]" {
		t.Fatalf("containers: %v (%s)", names, raw)
	}
	for _, c := range res.Manifest.Conflicts {
		if c.Key == "containers.json#2" || c.Key == "containers.json#5" {
			t.Fatalf("non-conflicting container changes recorded as conflict: %+v", c)
		}
	}
	got, _ := s.Get(res.Manifest.Files["opaque.css"].Chunks[0])
	if string(got) != "remote" { // later mtime
		t.Fatalf("opaque: %s", got)
	}
	var kept *snapshot.ConflictEntry
	for i, c := range res.Manifest.Conflicts {
		if c.Key == "opaque.css" {
			kept = &res.Manifest.Conflicts[i]
		}
	}
	if kept == nil || kept.Kept != "remote" {
		t.Fatalf("opaque conflict: %+v", res.Manifest.Conflicts)
	}
	if f, ok := kept.OtherFile(); !ok || f.Chunks[0] != l.Files["opaque.css"].Chunks[0] {
		t.Fatal("loser content not kept as a blob ref")
	}
	// the loser's chunks stay referenced so server GC keeps them
	found := false
	for _, id := range res.Manifest.Blobs() {
		if id == l.Files["opaque.css"].Chunks[0] {
			found = true
		}
	}
	if !found {
		t.Fatal("conflict blob not in Blobs()")
	}
}

func TestExtensionsPerFieldAndStorage(t *testing.T) {
	s := newStore()
	mk := func(version, active string, st string) *snapshot.ExtRecord {
		return &snapshot.ExtRecord{
			Entry:   map[string]json.RawMessage{"version": json.RawMessage(version), "active": json.RawMessage(active)},
			XPI:     ptr(s.file("xpi"+version, 1)),
			Storage: map[string]snapshot.FileEntry{"|storage.js": s.file(st, 1)},
		}
	}
	b := &snapshot.Manifest{V: 1, Layer: "common", Extensions: map[string]*snapshot.ExtRecord{"x@y": mk(`"1"`, `true`, "s0"), "gone@y": mk(`"1"`, `true`, "s0")}}
	l := &snapshot.Manifest{V: 1, Layer: "common", Extensions: map[string]*snapshot.ExtRecord{"x@y": mk(`"1"`, `false`, "s0"), "gone@y": mk(`"1"`, `true`, "s0"), "newl@y": mk(`"1"`, `true`, "n")}} // disabled locally
	r := &snapshot.Manifest{V: 1, Layer: "common", Extensions: map[string]*snapshot.ExtRecord{"x@y": mk(`"2"`, `true`, "s1")}}                                                                       // updated remotely, removed gone@y
	res := run(t, s, b, l, r)
	e := res.Manifest.Extensions["x@y"]
	if string(e.Entry["version"]) != `"2"` || string(e.Entry["active"]) != `false` {
		t.Fatalf("entry %v", e.Entry)
	}
	if got, _ := s.Get(e.Storage["|storage.js"].Chunks[0]); string(got) != "s1" {
		t.Fatalf("storage %s", got)
	}
	if _, ok := res.Manifest.Extensions["gone@y"]; ok {
		t.Fatal("remote removal of an untouched extension ignored")
	}
	if res.Manifest.Extensions["newl@y"] == nil {
		t.Fatal("local install lost")
	}
	if len(res.Manifest.Conflicts) != 0 {
		t.Fatalf("conflicts: %+v", res.Manifest.Conflicts)
	}
}

// A conflict resolved on one computer ("Keep current" / "Use other side" removes it from the head) must not come back
// when another computer that still carries the old list merges (the bug of 0.10.7: dismissed conflicts reappeared).
func TestResolvedConflictsStayResolved(t *testing.T) {
	s := newStore()
	old := snapshot.ConflictEntry{Kind: "pref", Key: "a", Kept: "remote", Other: []byte("1"), At: 10}
	other := snapshot.ConflictEntry{Kind: "pref", Key: "b", Kept: "local", Other: []byte("2"), At: 11}
	p := map[string]any{"x": int64(0)}
	b := &snapshot.Manifest{V: 1, Layer: "common", Prefs: p, Conflicts: []snapshot.ConflictEntry{old, other}}
	// resolved remotely: the head dropped "a"; this computer's local build still carries both (merge.Carry from base)
	r := &snapshot.Manifest{V: 1, Layer: "common", Prefs: map[string]any{"x": int64(1)}, Conflicts: []snapshot.ConflictEntry{other}}
	l := &snapshot.Manifest{V: 1, Layer: "common", Prefs: map[string]any{"x": int64(0), "y": int64(1)}, Conflicts: []snapshot.ConflictEntry{old, other}}
	res := run(t, s, b, l, r)
	if len(res.Manifest.Conflicts) != 1 || res.Manifest.Conflicts[0].Key != "b" {
		t.Fatalf("remotely resolved conflict came back: %+v", res.Manifest.Conflicts)
	}
	// resolved locally (this computer dismissed "b" and its push raced with a remote commit that still has it)
	l2 := &snapshot.Manifest{V: 1, Layer: "common", Prefs: map[string]any{"x": int64(0), "y": int64(1)}, Conflicts: []snapshot.ConflictEntry{old}}
	r2 := &snapshot.Manifest{V: 1, Layer: "common", Prefs: map[string]any{"x": int64(1)}, Conflicts: []snapshot.ConflictEntry{old, other}}
	res = run(t, s, b, l2, r2)
	if len(res.Manifest.Conflicts) != 1 || res.Manifest.Conflicts[0].Key != "a" {
		t.Fatalf("locally resolved conflict came back: %+v", res.Manifest.Conflicts)
	}
	// a conflict recorded on one side since base is kept, and new disagreements are added
	newer := snapshot.ConflictEntry{Kind: "pref", Key: "c", Kept: "remote", Other: []byte("3"), At: 12}
	r3 := &snapshot.Manifest{V: 1, Layer: "common", Prefs: map[string]any{"x": int64(1)}, Conflicts: []snapshot.ConflictEntry{old, other, newer}}
	l3 := &snapshot.Manifest{V: 1, Layer: "common", Prefs: map[string]any{"x": int64(2)}, Conflicts: []snapshot.ConflictEntry{old, other}}
	res = run(t, s, b, l3, r3)
	keys := ""
	for _, c := range res.Manifest.Conflicts {
		keys += c.Key
	}
	if keys != "abcx" {
		t.Fatalf("conflicts = %q (%+v)", keys, res.Manifest.Conflicts)
	}
}
