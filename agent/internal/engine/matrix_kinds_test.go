package engine

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"foxsync/internal/state"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

// The same lifecycle for every kind of entry (DESIGN 56). Both computers start from a head that lists one open entry of
// the kind (the merge that made it is not what is under test: the resolve and the rounds after it are).

type kindCase struct {
	name      string
	prep      func(t *testing.T, m state.Mapping) // what both computers carry on disk before the entry exists (bookmark store, add-on)
	swappable bool
	// seed puts the winner into the manifest; entry is the open entry (Other = the loser)
	seed  func(man *snapshot.Manifest)
	entry func() snapshot.ConflictEntry
	// value says what the manifest holds for the entry now
	value  func(man *snapshot.Manifest) string
	winner string
	loser  string
}

// writeAddon puts one installed add-on (and optionally a storage file of it) into a profile.
func writeAddon(t *testing.T, m state.Mapping, withStorage bool) {
	t.Helper()
	const ext, uuid = "ext1@example.org", "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	w, _ := zw.Create("manifest.json")
	_, _ = w.Write([]byte(`{"manifest_version":2,"name":"x","version":"1.0"}`))
	_ = zw.Close()
	wr := func(rel string, b []byte) {
		p := filepath.Join(m.Path, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	xpi := filepath.Join(m.Path, "extensions", ext+".xpi")
	wr("extensions/"+ext+".xpi", zb.Bytes())
	wr("extensions.json", []byte(`{"schemaVersion":37,"addons":[{"id":"`+ext+`","location":"app-profile","version":"1.0","active":true,"userDisabled":true,"path":`+string(rawJSON(xpi))+`}]}`))
	if withStorage {
		wr("storage/default/moz-extension+++"+uuid+"/storage.js", []byte("STORAGE"))
		wr("storage/default/moz-extension+++"+uuid+"/keep.json", []byte("KEEP")) // a second file: the last file of an add-on is not removed on restore
	}
	pb, _ := os.ReadFile(filepath.Join(m.Path, "prefs.js"))
	line := `user_pref("extensions.webextensions.uuids", "{\"` + ext + `\":\"` + uuid + `\"}");` + "\n"
	if !strings.Contains(string(pb), "webextensions.uuids") {
		_ = os.WriteFile(filepath.Join(m.Path, "prefs.js"), append(pb, []byte(line)...), 0o600)
	}
}

func rawJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func kindCases() []kindCase {
	const ext = "ext1@example.org"
	return []kindCase{
		{
			name: "look-with-parts", swappable: true,
			seed: func(m *snapshot.Manifest) { m.Look = &snapshot.Look{Avatar: "av-new", ThemeID: "new@example.org"} },
			entry: func() snapshot.ConflictEntry {
				return snapshot.ConflictEntry{Kind: "look", Key: "look", Kept: "local", At: time.Now().Unix(), Parts: []string{"icon", "theme"},
					Other: rawJSON(snapshot.Look{Avatar: "av-old", ThemeID: "old@example.org"})}
			},
			value: func(m *snapshot.Manifest) string {
				if m.Look == nil {
					return "none"
				}
				return m.Look.Avatar + "/" + m.Look.ThemeID
			},
			winner: "av-new/new@example.org", loser: "av-old/old@example.org",
		},
		{
			name: "bookmark-with-parts", prep: func(t *testing.T, m state.Mapping) { writePlaces(t, m, true) }, swappable: true,
			seed: func(m *snapshot.Manifest) {
				n := m.Bookmarks.Nodes["bmShop000001"]
				n.Title = "Shop new"
				n.Modified = time.Now().UnixMicro()
				m.Bookmarks.Nodes["bmShop000001"] = n
			},
			entry: func() snapshot.ConflictEntry {
				return snapshot.ConflictEntry{Kind: "bookmark", Key: "bmShop000001", Kept: "local", At: time.Now().Unix(), Parts: []string{"title"},
					Other: rawJSON(places.Node{Parent: "toolbar_____", Type: places.TypeBookmark, Title: "Shop old", URL: "https://example.org/", Modified: time.Now().Add(-time.Hour).UnixMicro()})}
			},
			value:  func(m *snapshot.Manifest) string { return m.Bookmarks.Nodes["bmShop000001"].Title },
			winner: "Shop new", loser: "Shop old",
		},
		{
			name: "file-removed-on-the-other-side", swappable: true,
			seed: func(m *snapshot.Manifest) {
				if m.Files == nil {
					m.Files = map[string]snapshot.FileEntry{}
				}
				m.Files["user.js"] = snapshot.FileEntry{Mode: 0o600, MTime: time.Now().Unix(), Size: 0}
			},
			entry: func() snapshot.ConflictEntry {
				return snapshot.ConflictEntry{Kind: "file", Key: "user.js", Kept: "local", At: time.Now().Unix(), Other: json.RawMessage("null")}
			},
			value: func(m *snapshot.Manifest) string {
				if _, ok := m.Files["user.js"]; ok {
					return "present"
				}
				return "absent"
			},
			winner: "present", loser: "absent",
		},
		{
			name: "extension-field", prep: func(t *testing.T, m state.Mapping) { writeAddon(t, m, false) }, swappable: true,
			seed: func(m *snapshot.Manifest) {
				m.Extensions[ext].Entry["userDisabled"] = json.RawMessage("false")
			},
			entry: func() snapshot.ConflictEntry {
				return snapshot.ConflictEntry{Kind: "extension", Key: "extension:" + ext + "#userDisabled", Kept: "local", At: time.Now().Unix(), Other: json.RawMessage("true")}
			},
			value: func(m *snapshot.Manifest) string {
				if r := m.Extensions[ext]; r != nil {
					return string(r.Entry["userDisabled"])
				}
				return "none"
			},
			winner: "false", loser: "true",
		},
		{
			name: "extension-file", prep: func(t *testing.T, m state.Mapping) { writeAddon(t, m, true) }, swappable: true,
			seed: func(m *snapshot.Manifest) {
				m.Extensions[ext].Entry["userDisabled"] = json.RawMessage("false")
			},
			entry: func() snapshot.ConflictEntry {
				return snapshot.ConflictEntry{Kind: "extension-file", Key: ext + "/|storage.js", Kept: "local", At: time.Now().Unix(), Other: json.RawMessage("null")}
			},
			value: func(m *snapshot.Manifest) string {
				if r := m.Extensions[ext]; r != nil {
					if _, ok := r.Storage["|storage.js"]; ok {
						return "present"
					}
				}
				return "absent"
			},
			winner: "present", loser: "absent",
		},
		{
			name: "not-swappable-keyed-json", swappable: false,
			seed: func(m *snapshot.Manifest) {},
			entry: func() snapshot.ConflictEntry {
				return snapshot.ConflictEntry{Kind: "keyed-json", Key: "containers.json#identities", Kept: "local", At: time.Now().Unix(), Other: json.RawMessage(`"x"`)}
			},
			value:  func(m *snapshot.Manifest) string { return "n/a" },
			winner: "n/a", loser: "n/a",
		},
	}
}

func TestResolvedConflictMatrixKinds(t *testing.T) {
	t.Parallel()
	for _, kc := range kindCases() {
		for _, action := range []string{"keep_current", "keep_other"} {
			if action == "keep_other" && !kc.swappable {
				continue // refused by design; asserted in runMatrixKind's own check
			}
			for _, base := range []mxBase{mxOwnPlain, mxOther} {
				for _, resolverOpen := range []bool{false, true} {
					for _, oth := range []mxOther2{mxOtherClosed, mxOtherOpen} {
						if kc.prep != nil && kc.name == "bookmark-with-parts" && oth == mxOtherOpen {
							continue // the hand-made places.sqlite of an open computer is a file conflict of its own; not what this matrix tests
						}
						name := fmt.Sprintf("%s/%s/%s/resolver-open=%v/%s", kc.name, action, base, resolverOpen, oth)
						t.Run(name, func(t *testing.T) { t.Parallel(); runMatrixKind(t, kc, action, base, resolverOpen, oth) })
					}
				}
			}
		}
	}
}

func TestNonSwappableEntryRefusesTheOtherSide(t *testing.T) {
	t.Parallel()
	kc := kindCases()[5]
	r, _ := seedKindRig(t, kc)
	cv := r.open(t, r.b)
	if len(cv) != 1 {
		t.Fatalf("want one entry, got %d", len(cv))
	}
	if _, err := r.b.ResolveConflicts(r.ctx, r.ma.LogicalID, "common", cv[0].Snapshot, map[string]string{cv[0].ID: "keep_other"}); err == nil {
		t.Fatal("an entry that cannot be swapped must refuse keep_other")
	}
	if n := len(r.open(t, r.b)); n != 1 {
		t.Fatalf("a refused resolve must leave the entry open, got %d", n)
	}
}

// seedKindRig builds two synced computers whose head lists one open entry of the kind.
func seedKindRig(t *testing.T, kc kindCase) (*stickRig, string) {
	t.Helper()
	r := newStickRig(t)
	if kc.prep != nil {
		kc.prep(t, r.ma)
		if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
			t.Fatal(err)
		}
		kc.prep(t, r.mb)
		for _, l := range layersOf(r.ma) {
			if s, _ := r.a.St.Base(r.ma.Key(), l.Name); s != "" {
				_ = r.b.St.SetBase(r.mb.Key(), l.Name, s)
			}
		}
	}
	head := r.head()
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", head)
	if err != nil {
		t.Fatal(err)
	}
	kc.seed(man)
	man.Conflicts = []snapshot.ConflictEntry{kc.entry()}
	if _, err := r.a.commitManifest(r.ctx, r.ma.LogicalID, "common", head, man); err != nil {
		t.Fatal(err)
	}
	for _, step := range []func() SyncOutcome{
		func() SyncOutcome { return r.a.SyncProfile(r.ctx, r.ma) },
		func() SyncOutcome { return r.b.SyncProfile(r.ctx, r.mb) },
	} {
		if out := step(); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	return r, kc.name
}

func headMan(t *testing.T, r *stickRig) *snapshot.Manifest {
	t.Helper()
	_, _, man, err := r.b.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	return man
}

func runMatrixKind(t *testing.T, kc kindCase, action string, base mxBase, resolverOpen bool, oth mxOther2) {
	r, _ := seedKindRig(t, kc)
	var releaseB, releaseA func()
	defer func() {
		if releaseB != nil {
			releaseB()
		}
		if releaseA != nil {
			releaseA()
		}
	}()
	if got := kc.value(headMan(t, r)); got != kc.winner {
		t.Fatalf("seed: head holds %q, want %q", got, kc.winner)
	}
	if n := len(r.open(t, r.b)); n != 1 {
		t.Fatalf("want one open entry before resolving, got %d", n)
	}
	switch base {
	case mxOwnPlain: // B opens its browser, changes something unrelated: its plain push lists the entry
		releaseB = holdProfileOpen(t, r.mb.Path)
		keepKSet(t, r.mb, "x0")
		if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StPushed {
			t.Fatalf("want a plain push, got %+v %v", res, err)
		}
	case mxOther: // A pushes an unrelated change on top; B pulls it while closed, then opens
		keepKSetPref(t, r.ma, "other.a", "from-A-edit")
		if res, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil || res[0].Status != StPushed {
			t.Fatalf("want A's plain push, got %+v %v", res, err)
		}
		if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
			t.Fatal(out.Err)
		}
		releaseB = holdProfileOpen(t, r.mb.Path)
	}
	if !resolverOpen && releaseB != nil {
		releaseB()
		releaseB = nil
	}
	if oth == mxOtherOpen {
		releaseA = holdProfileOpen(t, r.ma.Path)
	}
	r.resolve(t, r.b, action)
	want := kc.winner
	if action == "keep_other" {
		want = kc.loser
	}
	if got := kc.value(headMan(t, r)); got != want {
		t.Fatalf("after resolving the head holds %q, want %q", got, want)
	}
	check := func(round string) {
		t.Helper()
		if n := len(r.open(t, r.a)) + len(r.open(t, r.b)); n != 0 {
			t.Fatalf("%s: a resolved conflict is open again (%d): A %+v", round, n, r.open(t, r.a))
		}
		if hm := headMan(t, r); len(hm.Conflicts) != 0 {
			t.Fatalf("%s: the head lists %d open entries: %+v", round, len(hm.Conflicts), hm.Conflicts)
		}
		if got := kc.value(headMan(t, r)); got != want {
			t.Fatalf("%s: head holds %q, want %q", round, got, want)
		}
	}
	for i := 0; i < 3; i++ {
		round := fmt.Sprintf("round %d", i+1)
		keepKSet(t, r.mb, fmt.Sprintf("b%d", i))
		if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
			t.Fatalf("%s: B: %v", round, out.Err)
		}
		keepKSetPref(t, r.ma, "other.a", fmt.Sprintf("a%d", i))
		if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
			t.Fatalf("%s: A: %v", round, out.Err)
		}
		check(round)
	}
	for i := 0; i < 2; i++ {
		_ = r.b.SyncProfile(r.ctx, r.mb)
		_ = r.a.SyncProfile(r.ctx, r.ma)
	}
	before, was := r.head(), headMan(t, r)
	ob := r.b.SyncProfile(r.ctx, r.mb)
	mid := r.head()
	oa := r.a.SyncProfile(r.ctx, r.ma)
	if after := r.head(); after != before {
		x, _ := was.Marshal()
		y, _ := headMan(t, r).Marshal()
		t.Fatalf("quiet round committed %s (head was %s, %s after B)\nB: %v %s\nA: %v %s\nbefore: %s\nafter:  %s", after, before, mid, ob.Err, ob.Note, oa.Err, oa.Note, x, y)
	}
	if releaseB != nil {
		releaseB()
	}
	if releaseA != nil {
		releaseA()
	}
	for i := 0; i < 2; i++ {
		if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
			t.Fatal(out.Err)
		}
		if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	check("after close")
}
