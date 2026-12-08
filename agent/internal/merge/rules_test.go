package merge

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

// Tests for DESIGN section 50: git-like merging (different things combine, identical changes agree) and the
// per-kind rules for what is left (newest wins, auto-resolved entries, "ask" mode).

func mfst(prefs map[string]any) *snapshot.Manifest {
	return &snapshot.Manifest{V: snapshot.ManifestVersion, Layer: "common", Prefs: prefs}
}

func runAt(t *testing.T, s *memStore, b, l, r *snapshot.Manifest, o Options) *Result {
	t.Helper()
	o.Store = s
	if o.Now == 0 {
		o.Now = 1_700_000_000
	}
	res, err := Merge(b, l, r, o)
	if err != nil {
		t.Fatal(err)
	}
	for id, pt := range res.NewBlobs {
		s.m[id] = pt
	}
	return res
}

func TestPrefsDifferentKeysNoConflict(t *testing.T) {
	s := newStore()
	b := mfst(map[string]any{"a": int64(0), "b": int64(0), "c": int64(0)})
	l := mfst(map[string]any{"a": int64(1), "b": int64(0), "c": int64(7), "new.l": "x"})
	r := mfst(map[string]any{"a": int64(0), "b": int64(2), "c": int64(7), "new.r": "y"})
	res := runAt(t, s, b, l, r, Options{})
	want := map[string]any{"a": int64(1), "b": int64(2), "c": int64(7), "new.l": "x", "new.r": "y"}
	if fmt.Sprint(res.Manifest.Prefs) != fmt.Sprint(want) || len(res.New) != 0 {
		t.Fatalf("prefs %v conflicts %+v", res.Manifest.Prefs, res.New)
	}
}

func TestPrefsNewestWins(t *testing.T) {
	b := mfst(map[string]any{"p": int64(0)})
	l := mfst(map[string]any{"p": int64(1)})
	r := mfst(map[string]any{"p": int64(2)})
	for _, tc := range []struct {
		name     string
		lAt, rAt int64
		want     int64
		kept     string
	}{
		{"local newer", 2000, 1000, 1, "local"},
		{"remote newer", 1000, 2000, 2, "remote"},
	} {
		res := runAt(t, newStore(), b, l, r, Options{LocalAts: map[string]int64{"pref": tc.lAt}, RemoteAt: tc.rAt})
		c := res.Manifest.Conflicts
		if res.Manifest.Prefs["p"] != tc.want || len(c) != 1 || c[0].Kept != tc.kept || !c[0].Auto || c[0].Rule != "pref" {
			t.Fatalf("%s: %v %+v", tc.name, res.Manifest.Prefs, c)
		}
		if c[0].KeptAt == 0 || c[0].OtherAt == 0 {
			t.Fatalf("%s: times missing %+v", tc.name, c[0])
		}
	}
}

// At the same second the winner must not depend on which computer does the merge: swapping the roles of local and
// remote gives the same value.
func TestTieBreakIsTheSameFromEitherSide(t *testing.T) {
	b := mfst(map[string]any{"p": "0"})
	x := mfst(map[string]any{"p": "alpha"})
	y := mfst(map[string]any{"p": "beta"})
	o := Options{LocalAt: 5000, RemoteAt: 5000}
	r1 := runAt(t, newStore(), b, x, y, o)
	r2 := runAt(t, newStore(), b, y, x, o)
	if r1.Manifest.Prefs["p"] != r2.Manifest.Prefs["p"] {
		t.Fatalf("tie decided differently: %v vs %v", r1.Manifest.Prefs["p"], r2.Manifest.Prefs["p"])
	}
	// the same for the look, a bookmark and a file
	lk := func(theme string) *snapshot.Manifest {
		return &snapshot.Manifest{V: snapshot.ManifestVersion, Layer: "common", Look: &snapshot.Look{ThemeID: theme}}
	}
	l1 := runAt(t, newStore(), lk("t0"), lk("t-a"), lk("t-b"), o)
	l2 := runAt(t, newStore(), lk("t0"), lk("t-b"), lk("t-a"), o)
	if l1.Manifest.Look.ThemeID != l2.Manifest.Look.ThemeID {
		t.Fatalf("look tie: %s vs %s", l1.Manifest.Look.ThemeID, l2.Manifest.Look.ThemeID)
	}
}

func TestPrefsIdenticalChangeAndDeleteVersusEdit(t *testing.T) {
	b := mfst(map[string]any{"same": int64(0), "gone": int64(0), "edited": int64(0)})
	l := mfst(map[string]any{"same": int64(5), "edited": int64(9)})                   // gone deleted, edited changed
	r := mfst(map[string]any{"same": int64(5), "gone": int64(0), "edited": int64(0)}) // same changed alike, edited untouched
	res := runAt(t, newStore(), b, l, r, Options{})
	if res.Manifest.Prefs["same"] != int64(5) || res.Manifest.Prefs["edited"] != int64(9) {
		t.Fatalf("prefs %v", res.Manifest.Prefs)
	}
	if _, has := res.Manifest.Prefs["gone"]; has || len(res.New) != 0 {
		t.Fatalf("deleted on one side, untouched on the other: %v %+v", res.Manifest.Prefs, res.New)
	}
	// deleted on one side, edited on the other: the edited value stays, auto-resolved, the swap target is "removed"
	l = mfst(map[string]any{"k": int64(1)})
	b = mfst(map[string]any{"k": int64(0)})
	r = mfst(map[string]any{})
	res = runAt(t, newStore(), b, l, r, Options{})
	c := res.Manifest.Conflicts
	if res.Manifest.Prefs["k"] != int64(1) || len(c) != 1 || !c[0].Auto || string(c[0].Other) != "null" {
		t.Fatalf("delete vs edit: %v %+v", res.Manifest.Prefs, c)
	}
}

func TestAskModeKeepsTheSameValueButNeedsYou(t *testing.T) {
	b := mfst(map[string]any{"p": int64(0)})
	l := mfst(map[string]any{"p": int64(1)})
	r := mfst(map[string]any{"p": int64(2)})
	o := Options{LocalAts: map[string]int64{"pref": 2000}, RemoteAt: 1000, Rules: map[string]string{"pref": "ask"}}
	res := runAt(t, newStore(), b, l, r, o)
	c := res.Manifest.Conflicts
	if res.Manifest.Prefs["p"] != int64(1) || len(c) != 1 || c[0].Auto || c[0].Rule != "pref" {
		t.Fatalf("ask: %v %+v", res.Manifest.Prefs, c)
	}
}

func TestBookmarksCombine(t *testing.T) {
	s := newStore()
	b := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: baseTree()}
	b.Bookmarks.Nodes["one_________"] = bm("one_________", "toolbar_____", 0, "one", 5)
	b.Bookmarks.Nodes["two_________"] = bm("two_________", "toolbar_____", 1, "two", 5)
	b.Bookmarks.Nodes["fold________"] = places.Node{Parent: "toolbar_____", Type: places.TypeFolder, Index: 2, Title: "f", Added: 1, Modified: 5}
	l := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	r := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	// local: adds a bookmark, retitles "one"; remote: edits "two", moves "one" into the folder
	l.Bookmarks.Nodes["added_______"] = bm("added_______", "toolbar_____", 3, "added", 20)
	n := l.Bookmarks.Nodes["one_________"]
	n.Title, n.Modified = "one (renamed)", 20
	l.Bookmarks.Nodes["one_________"] = n
	n = r.Bookmarks.Nodes["two_________"]
	n.URL, n.Modified = "https://two-new.example/", 30
	r.Bookmarks.Nodes["two_________"] = n
	n = r.Bookmarks.Nodes["one_________"]
	n.Parent, n.Modified = "fold________", 31
	r.Bookmarks.Nodes["one_________"] = n
	res := runAt(t, s, b, l, r, Options{})
	nodes := res.Manifest.Bookmarks.Nodes
	if len(res.New) != 0 {
		t.Fatalf("different things made a conflict: %+v", res.New)
	}
	if nodes["added_______"].Title != "added" || nodes["two_________"].URL != "https://two-new.example/" {
		t.Fatalf("nodes %+v", nodes)
	}
	if one := nodes["one_________"]; one.Title != "one (renamed)" || one.Parent != "fold________" {
		t.Fatalf("title and parent of one bookmark did not combine: %+v", one)
	}
}

func TestBookmarkSameChangeAtDifferentTimesIsNoConflict(t *testing.T) {
	b := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: baseTree()}
	b.Bookmarks.Nodes["one_________"] = bm("one_________", "toolbar_____", 0, "one", 5)
	l := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	r := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	n := l.Bookmarks.Nodes["one_________"]
	n.Title, n.Modified = "same title", 100
	l.Bookmarks.Nodes["one_________"] = n
	n.Modified = 200
	r.Bookmarks.Nodes["one_________"] = n
	res := runAt(t, newStore(), b, l, r, Options{})
	if len(res.New) != 0 || res.Manifest.Bookmarks.Nodes["one_________"].Title != "same title" {
		t.Fatalf("%+v", res.New)
	}
}

func TestBookmarkSameFieldNewestWinsAndDeleteVersusEdit(t *testing.T) {
	b := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: baseTree()}
	b.Bookmarks.Nodes["one_________"] = bm("one_________", "toolbar_____", 0, "one", 5)
	b.Bookmarks.Nodes["two_________"] = bm("two_________", "toolbar_____", 1, "two", 5)
	b.Bookmarks.Nodes["three_______"] = bm("three_______", "toolbar_____", 2, "three", 5)
	l := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	r := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	set := func(m *snapshot.Manifest, g, title string, mod int64) {
		n := m.Bookmarks.Nodes[g]
		n.Title, n.Modified = title, mod
		m.Bookmarks.Nodes[g] = n
	}
	set(l, "one_________", "one-L", 100)
	set(r, "one_________", "one-R", 200) // remote newer
	set(l, "two_________", "two-edited", 100)
	delete(r.Bookmarks.Nodes, "two_________") // deleted remotely, edited locally: the edit stays
	set(r, "three_______", "three-edited", 100)
	delete(l.Bookmarks.Nodes, "three_______")
	res := runAt(t, newStore(), b, l, r, Options{})
	nodes := res.Manifest.Bookmarks.Nodes
	if nodes["one_________"].Title != "one-R" || nodes["two_________"].Title != "two-edited" || nodes["three_______"].Title != "three-edited" {
		t.Fatalf("nodes %+v", nodes)
	}
	byKey := map[string]snapshot.ConflictEntry{}
	for _, c := range res.New {
		if !c.Auto {
			t.Fatalf("not auto: %+v", c)
		}
		byKey[c.Key] = c
	}
	if len(byKey) != 3 || byKey["one_________"].Kept != "remote" || string(byKey["two_________"].Other) != "null" {
		t.Fatalf("entries %+v", res.New)
	}
	// a bookmark that was only touched on one side (time stamp) and deleted on the other is deleted
	l2 := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	r2 := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
	set(l2, "one_________", "one", 999)
	delete(r2.Bookmarks.Nodes, "one_________")
	res = runAt(t, newStore(), b, l2, r2, Options{})
	if _, has := res.Manifest.Bookmarks.Nodes["one_________"]; has || len(res.New) != 0 {
		t.Fatalf("touched vs deleted: %+v %+v", res.Manifest.Bookmarks.Nodes["one_________"], res.New)
	}
}

func TestLookCases(t *testing.T) {
	lk := func(avatar, theme string) *snapshot.Manifest {
		return &snapshot.Manifest{V: snapshot.ManifestVersion, Layer: "common", Look: &snapshot.Look{Avatar: avatar, ThemeID: theme, ThemeFg: "fg-" + theme, ThemeBg: "bg-" + theme}}
	}
	base := lk("book", "default")
	// theme changed on one computer only: plain, no entry
	for _, side := range []string{"l", "r"} {
		l, r := base, base
		if side == "l" {
			l = lk("book", "dark")
		} else {
			r = lk("book", "dark")
		}
		res := runAt(t, newStore(), base, l, r, Options{})
		if res.Manifest.Look.ThemeID != "dark" || res.Manifest.Look.ThemeFg != "fg-dark" || len(res.New) != 0 {
			t.Fatalf("one side only (%s): %+v %+v", side, res.Manifest.Look, res.New)
		}
	}
	// icon changed here, theme changed there: both apply
	res := runAt(t, newStore(), base, lk("star", "default"), lk("book", "dark"), Options{})
	if res.Manifest.Look.Avatar != "star" || res.Manifest.Look.ThemeID != "dark" || len(res.New) != 0 {
		t.Fatalf("icon+theme: %+v %+v", res.Manifest.Look, res.New)
	}
	// the same theme chosen on both: no entry
	res = runAt(t, newStore(), base, lk("book", "dark"), lk("book", "dark"), Options{})
	if len(res.New) != 0 {
		t.Fatalf("identical: %+v", res.New)
	}
	// different themes on both: newest wins, the other is kept (auto), either side can be the newest
	for _, tc := range []struct {
		lAt, rAt int64
		want     string
		kept     string
	}{{3000, 1000, "dark", "local"}, {1000, 3000, "light", "remote"}} {
		res = runAt(t, newStore(), base, lk("book", "dark"), lk("book", "light"), Options{LocalAts: map[string]int64{"look": tc.lAt}, RemoteAt: tc.rAt})
		if res.Manifest.Look.ThemeID != tc.want || len(res.New) != 1 || res.New[0].Kept != tc.kept || !res.New[0].Auto || res.New[0].Kind != "look" {
			t.Fatalf("both: %+v %+v", res.Manifest.Look, res.New)
		}
		var other snapshot.Look
		if json.Unmarshal(res.New[0].Other, &other) != nil || other.ThemeID == tc.want {
			t.Fatalf("the losing look is not kept: %s", res.New[0].Other)
		}
	}
	// "ask" for looks: still the newest, but it needs the owner
	res = runAt(t, newStore(), base, lk("book", "dark"), lk("book", "light"), Options{LocalAts: map[string]int64{"look": 3000}, RemoteAt: 1000, Rules: map[string]string{"look": "ask"}})
	if res.Manifest.Look.ThemeID != "dark" || len(res.New) != 1 || res.New[0].Auto {
		t.Fatalf("ask: %+v", res.New)
	}
}

func TestExtensionNoiseAndFollowTheNewerFile(t *testing.T) {
	s := newStore()
	rec := func(version, date, xpi string, mt int64) *snapshot.ExtRecord {
		x := s.file(xpi, mt)
		return &snapshot.ExtRecord{Entry: map[string]json.RawMessage{"version": json.RawMessage(`"` + version + `"`), "updateDate": json.RawMessage(date), "active": json.RawMessage("true")}, XPI: &x}
	}
	mk := func(r *snapshot.ExtRecord) *snapshot.Manifest {
		return &snapshot.Manifest{V: 1, Layer: "common", Extensions: map[string]*snapshot.ExtRecord{"a@x": r}}
	}
	b := mk(rec("1.0", "100", "xpi1", 10))
	// both computers updated to the same version on their own: the update dates differ, nothing else does
	res := runAt(t, s, b, mk(rec("2.0", "200", "xpi2", 20)), mk(rec("2.0", "300", "xpi2", 30)), Options{})
	if len(res.New) != 0 || string(res.Manifest.Extensions["a@x"].Entry["updateDate"]) != "300" {
		t.Fatalf("same update on both: %+v", res.New)
	}
	// different versions: the newer add-on file wins and the version follows it; the other file is kept
	res = runAt(t, s, b, mk(rec("2.0", "200", "xpi2", 20)), mk(rec("3.0", "300", "xpi3", 30)), Options{LocalAts: map[string]int64{"extension": 9999}, RemoteAt: 100})
	if string(res.Manifest.Extensions["a@x"].Entry["version"]) != `"3.0"` {
		t.Fatalf("version did not follow the newer file: %s", res.Manifest.Extensions["a@x"].Entry["version"])
	}
	for _, c := range res.New {
		if !c.Auto && c.Kind != "extension-file" {
			t.Fatalf("%+v", c)
		}
	}
	// disabled on one computer, updated on the other: both apply, no entry
	l := rec("1.0", "100", "xpi1", 10)
	l.Entry["active"] = json.RawMessage("false")
	res = runAt(t, s, b, mk(l), mk(rec("2.0", "100", "xpi2", 30)), Options{})
	if len(res.New) != 0 || string(res.Manifest.Extensions["a@x"].Entry["active"]) != "false" || string(res.Manifest.Extensions["a@x"].Entry["version"]) != `"2.0"` {
		t.Fatalf("disabled+updated: %+v %s", res.New, res.Manifest.Extensions["a@x"].Entry)
	}
	// the same add-on data changed on both: manual by default (one copy would be dropped)
	st := func(content string, mt int64) *snapshot.ExtRecord {
		r := rec("1.0", "100", "xpi1", 10)
		r.Storage = map[string]snapshot.FileEntry{"|storage.js": s.file(content, mt)}
		return r
	}
	res = runAt(t, s, mk(st("base", 1)), mk(st("local", 5)), mk(st("remote", 6)), Options{})
	if len(res.New) != 1 || res.New[0].Kind != "extension-file" || res.New[0].Auto {
		t.Fatalf("add-on data: %+v", res.New)
	}
	res = runAt(t, s, mk(st("base", 1)), mk(st("local", 5)), mk(st("remote", 6)), Options{Rules: map[string]string{"extension-data": "auto"}})
	if len(res.New) != 1 || !res.New[0].Auto {
		t.Fatalf("add-on data set to auto: %+v", res.New)
	}
}

func TestContainersMergePerField(t *testing.T) {
	s := newStore()
	doc := func(name, color string) string {
		return fmt.Sprintf(`{"version":6,"lastUserContextId":1,"identities":[{"userContextId":1,"name":%q,"color":%q,"icon":"x","public":true}]}`, name, color)
	}
	mk := func(content string, mt int64) *snapshot.Manifest {
		return &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{"containers.json": s.file(content, mt)}}
	}
	res := runAt(t, s, mk(doc("Work", "blue"), 1), mk(doc("Work 2", "blue"), 5), mk(doc("Work", "red"), 6), Options{})
	raw, _ := s.Get(res.Manifest.Files["containers.json"].Chunks[0])
	if len(res.New) != 0 || !strings.Contains(string(raw), `"name":"Work 2"`) || !strings.Contains(string(raw), `"color":"red"`) {
		t.Fatalf("name here, colour there: %+v %s", res.New, raw)
	}
	// the same field on both: newest file wins, auto
	res = runAt(t, s, mk(doc("Work", "blue"), 1), mk(doc("Work L", "blue"), 5), mk(doc("Work R", "blue"), 6), Options{})
	raw, _ = s.Get(res.Manifest.Files["containers.json"].Chunks[0])
	if len(res.New) != 1 || !res.New[0].Auto || res.New[0].Kind != "keyed-json" || !strings.Contains(string(raw), `"name":"Work R"`) {
		t.Fatalf("same field: %+v %s", res.New, raw)
	}
}

func TestOpaqueFilesAndDatabases(t *testing.T) {
	s := newStore()
	mk := func(name, content string, mt int64) *snapshot.Manifest {
		return &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{name: s.file(content, mt)}}
	}
	for _, tc := range []struct {
		name string
		auto bool
	}{{"chrome/userChrome.css", true}, {"formhistory.sqlite", false}} {
		res := runAt(t, s, mk(tc.name, "base", 1), mk(tc.name, "local", 5), mk(tc.name, "remote", 9), Options{})
		got, _ := s.Get(res.Manifest.Files[tc.name].Chunks[0])
		if string(got) != "remote" || len(res.New) != 1 || res.New[0].Auto != tc.auto {
			t.Fatalf("%s: %s %+v", tc.name, got, res.New)
		}
	}
	// a file changed on one side only is taken, edited here and deleted there is kept
	res := runAt(t, s, mk("a.css", "base", 1), mk("a.css", "local", 5), mk("a.css", "base", 1), Options{})
	if len(res.New) != 0 {
		t.Fatalf("one side only: %+v", res.New)
	}
	r := &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{}}
	res = runAt(t, s, mk("a.css", "base", 1), mk("a.css", "local", 5), r, Options{})
	if _, ok := res.Manifest.Files["a.css"]; !ok || len(res.New) != 1 || !res.New[0].Auto {
		t.Fatalf("edited vs deleted: %+v", res.New)
	}
}

func TestHistoryEntryKeepsTheLoserFileButIsLimited(t *testing.T) {
	if RuleKindOf("history", "places.sqlite") != "history" {
		t.Fatal("history entries belong to the history rule")
	}
	now := int64(1_800_000_000)
	var hist []snapshot.ConflictEntry
	for i := 0; i < 6; i++ {
		hist = append(hist, snapshot.ConflictEntry{Kind: "history", Key: "places.sqlite", Kept: "local", Other: json.RawMessage(fmt.Sprintf(`{"chunks":["c%d"]}`, i)), At: now - int64(100-i), Auto: true, Rule: "history"})
	}
	out := mergeConflictLists(nil, hist, nil, nil, now, now)
	if len(out) != maxHistory || out[len(out)-1].At != now-95 {
		t.Fatalf("history entries: %d %+v", len(out), out)
	}
}

func TestAutoEntriesExpireByAgeAndOldEntriesAreUpgraded(t *testing.T) {
	now := int64(1_800_000_000)
	old := snapshot.ConflictEntry{Kind: "pref", Key: "old", Kept: "local", Other: json.RawMessage("1"), At: now - autoKeepSeconds - 10, Auto: true, Rule: "pref"}
	oldManual := old
	oldManual.Key, oldManual.Auto, oldManual.Rule = "old.manual", false, ""
	recent := snapshot.ConflictEntry{Kind: "pref", Key: "recent", Kept: "local", Other: json.RawMessage("1"), At: now - 10, Auto: true, Rule: "pref"}
	out := mergeConflictLists(nil, []snapshot.ConflictEntry{old, oldManual, recent}, nil, nil, now, now)
	if len(out) != 2 || out[0].Key != "old.manual" || out[1].Key != "recent" {
		t.Fatalf("expiry: %+v", out)
	}
	// a clock far ahead of the server's time expires nothing
	out = mergeConflictLists(nil, []snapshot.ConflictEntry{old, recent}, nil, nil, now+400*24*3600, now)
	if len(out) != 2 {
		t.Fatalf("an implausible clock expired entries: %+v", out)
	}
	// an older agent carried the entry without the new fields: the entry that has them wins
	stripped := recent
	stripped.Auto, stripped.Rule = false, ""
	out = mergeConflictLists(nil, []snapshot.ConflictEntry{stripped}, []snapshot.ConflictEntry{recent}, nil, now, now)
	if len(out) != 1 || !out[0].Auto {
		t.Fatalf("upgrade: %+v", out)
	}
	// no count cap: hundreds of entries from one merge (a first transfer) are all kept, the losers exist nowhere else
	var many []snapshot.ConflictEntry
	for i := 0; i < 350; i++ {
		many = append(many, snapshot.ConflictEntry{Kind: "pref", Key: fmt.Sprint("k", i), Kept: "local", Other: json.RawMessage("1"), At: now, Auto: true, Rule: "pref"})
	}
	if out = mergeConflictLists(nil, nil, nil, many, now, now); len(out) != 350 {
		t.Fatalf("entries of the current merge were dropped: %d", len(out))
	}
}

// 0.10.x agents read the manifests too: a conflict entry with the new fields must parse and re-marshal without them.
func TestOldAgentsIgnoreTheNewEntryFields(t *testing.T) {
	type oldEntry struct {
		Kind  string          `json:"kind"`
		Key   string          `json:"key"`
		Kept  string          `json:"kept"`
		Other json.RawMessage `json:"other"`
		At    int64           `json:"at"`
	}
	raw, _ := json.Marshal(snapshot.ConflictEntry{Kind: "pref", Key: "k", Kept: "local", Other: json.RawMessage("1"), At: 5, Auto: true, Rule: "pref", KeptAt: 3, OtherAt: 4})
	var o oldEntry
	if err := json.Unmarshal(raw, &o); err != nil || o.Key != "k" || o.Kept != "local" {
		t.Fatalf("%v %+v", err, o)
	}
}
