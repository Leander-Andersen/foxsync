package engine

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"foxsync/internal/chromium"
	"foxsync/internal/paths"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

const (
	extA  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	extB  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	theme = "cccccccccccccccccccccccccccccccc"
)

func storeComputer(t *testing.T, family string) (*Engine, state.Mapping) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("store installs are read on Linux only")
	}
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "chromium", "Default")
	writeFile(t, filepath.Join(dir, "Preferences"), "{}")
	writeFile(t, filepath.Join(dir, "..", "Local State"), `{"profile":{"info_cache":{"Default":{"name":"Alice"}}}}`)
	m := state.Mapping{Path: filepath.Clean(dir), Family: family, LogicalID: "L", LogicalName: "Home"}
	e := &Engine{St: &state.State{Env: paths.Env{Home: home, DataDir: filepath.Join(home, "data"), ConfigDir: filepath.Join(home, "conf")}}, Cfg: &state.Config{Mappings: []state.Mapping{m}}}
	return e, m
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// one round of this computer: what it has (installed, removed) against the synced list
func round(e *Engine, m state.Mapping, base map[string]string, installed map[string]string, removed ...string) map[string]string {
	st := &snapshot.Staged{Store: &snapshot.StoreState{Installed: installed, Removed: map[string]bool{}}}
	for _, id := range removed {
		st.Store.Removed[id] = true
	}
	baseM, man := &snapshot.Manifest{}, &snapshot.Manifest{}
	snapshot.SetStoreItems(baseM, base)
	e.storeSet(m, st, man, baseM)
	e.commitStore(m, st)
	return snapshot.StoreItems(man.Prefs)
}

// An extension removed on one computer is removed nowhere else, and is no longer announced.
func TestStoreListAcrossComputers(t *testing.T) {
	a, am := storeComputer(t, "chromium")
	b, bm := storeComputer(t, "chromium")
	x := map[string]string{extA: "extension"}
	set := round(a, am, nil, x)
	want := func(label string, got, w map[string]string) {
		t.Helper()
		if !maps.Equal(got, w) {
			t.Fatalf("%s: %v, want %v", label, got, w)
		}
	}
	want("A announces", set, x)
	want("B lacks it, the list stays", round(b, bm, set, nil), x)
	if err := b.InstallStoreItems(bm); err != nil {
		t.Fatal(err)
	}
	file := storeFile(bm.Path, extA)
	body, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(body), chromeStoreURL) {
		t.Fatalf("no file for B: %v %s", err, body)
	}
	want("B installed it", round(b, bm, set, x), x)
	set = round(a, am, set, nil) // removed on A
	want("removed on A", set, map[string]string{})
	want("B keeps it and does not announce it again", round(b, bm, set, x), map[string]string{})
	if _, err := os.Stat(file); err != nil {
		t.Fatal("foxsync removed the file, which removes the extension")
	}
}

// Removed by the person on the receiver, before and after this computer ever said it had it.
func TestStoreRemovedOnTheReceiver(t *testing.T) {
	x := map[string]string{extA: "extension"}
	for _, installedFirst := range []bool{true, false} {
		b, bm := storeComputer(t, "chromium")
		round(b, bm, x, nil)
		b.noteShared(bm, &snapshot.Manifest{Prefs: map[string]any{snapshot.StorePref + extA: `"extension"`}})
		if err := b.InstallStoreItems(bm); err != nil {
			t.Fatal(err)
		}
		if installedFirst {
			round(b, bm, x, x)
		}
		if got := round(b, bm, x, nil, extA); len(got) != 0 {
			t.Fatalf("installedFirst=%v: still announced: %v", installedFirst, got)
		}
	}
}

func TestStoreWhenNothingIsWritten(t *testing.T) {
	share := func(e *Engine, m state.Mapping, kind, id string) *StoreStatus {
		t.Helper()
		e.noteShared(m, &snapshot.Manifest{Prefs: map[string]any{snapshot.StorePref + id: `"` + kind + `"`}})
		if err := e.InstallStoreItems(m); err != nil {
			t.Fatal(err)
		}
		return e.StoreStatusOf(m)
	}
	check := func(label string, e *Engine, m state.Mapping, st *StoreStatus, id string) {
		t.Helper()
		if _, err := os.Stat(storeFile(m.Path, id)); err == nil {
			t.Fatalf("%s: a file was written", label)
		}
		if len(st.Items) != 1 || st.Items[0].State != StoreByHand || st.Items[0].Why == "" || !strings.Contains(st.Items[0].Link, id) {
			t.Fatalf("%s: %+v", label, st.Items)
		}
	}
	e, m := storeComputer(t, "edge")
	check("theme elsewhere", e, m, share(e, m, "theme", theme), theme)
	for label, prefs := range map[string]string{"own theme": `{"extensions":{"theme":{"id":"dddddddddddddddddddddddddddddddd"}}}`,
		"own colour": `{"browser":{"theme":{"user_color2":-123}}}`} {
		e, m = storeComputer(t, "chromium")
		writeFile(t, filepath.Join(m.Path, "Preferences"), prefs)
		check(label, e, m, share(e, m, "theme", theme), theme)
	}
	// no theme of its own: installed; a different one later is only listed
	e, m = storeComputer(t, "brave")
	writeFile(t, filepath.Join(m.Path, "Preferences"), `{"extensions":{"theme":{"id":""}},"browser":{"theme":{"follows_system_colors":false}}}`)
	share(e, m, "theme", theme)
	if _, err := os.Stat(storeFile(m.Path, theme)); err != nil {
		t.Fatal("no theme file for a profile without a theme")
	}
	share(e, m, "theme", extB)
	if _, err := os.Stat(storeFile(m.Path, extB)); err == nil {
		t.Fatal("a second theme was set up")
	}
	e, m = storeComputer(t, "opera")
	check("opera", e, m, share(e, m, "extension", extA), extA)
	e, m = storeComputer(t, "chromium")
	check("edge's store elsewhere", e, m, share(e, m, "edge", extA), extA)
	e, m = storeComputer(t, "chromium")
	writeFile(t, filepath.Join(m.Path, "..", "Profile 1", "Preferences"), "{}")
	check("a second profile that does not sync it", e, m, share(e, m, "extension", extA), extA)
	e, m = storeComputer(t, "chromium")
	if err := e.SetStoreAuto(m, false); err != nil {
		t.Fatal(err)
	}
	check("switched off", e, m, share(e, m, "extension", extA), extA)
	if err := e.SetStoreAuto(m, true); err != nil {
		t.Fatal(err)
	}
	if st := e.StoreStatusOf(m); st.Items[0].State != StoreWaiting {
		t.Fatalf("switched on: %+v", st.Items)
	}

	// a second profile added later: the file stays, nothing new is written, the page says who gets it
	writeFile(t, filepath.Join(m.Path, "..", "Profile 1", "Preferences"), "{}")
	st := share(e, m, "extension", extB)
	if _, err := os.Stat(storeFile(m.Path, extA)); err != nil {
		t.Fatal("the file was removed")
	}
	if _, err := os.Stat(storeFile(m.Path, extB)); err == nil || st.Note == "" {
		t.Fatalf("new file or no note: %+v", st)
	}

	// a file foxsync did not write stays as it is; a bad id never becomes a file
	e, m = storeComputer(t, "chromium")
	writeFile(t, storeFile(m.Path, extA), "theirs")
	share(e, m, "extension", extA)
	if b, _ := os.ReadFile(storeFile(m.Path, extA)); string(b) != "theirs" {
		t.Fatalf("overwritten: %s", b)
	}
	if got := snapshot.StoreItems(map[string]any{snapshot.StorePref + "../../../../tmp/x": `"extension"`}); len(got) != 0 {
		t.Fatalf("bad id taken: %v", got)
	}
}

// Only what the person got from a store: not the browser's own, a policy's or a folder's; of the themes the one in use.
func TestReadStore(t *testing.T) {
	src := `{"extensions":{"theme":{"id":"` + theme + `"},"external_uninstalls":["` + extB + `"],"settings":{
		"` + extA + `":{"location":1,"from_webstore":true},
		"` + theme + `":{"location":6,"from_webstore":true,"manifest":{"theme":{},"name":"Night"}},
		"dddddddddddddddddddddddddddddddd":{"location":1,"from_webstore":true,"manifest":{"theme":{}}},
		"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee":{"location":1,"from_webstore":true,"was_installed_by_default":true},
		"ffffffffffffffffffffffffffffffff":{"location":4,"from_webstore":false},
		"gggggggggggggggggggggggggggggggg":{"location":9,"from_webstore":true},
		"hhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhh":{"location":6,"manifest":{"update_url":"https://edge.microsoft.com/extensionwebstorebase/v1/crx"}},
		"iiiiiiiiiiiiiiiiiiiiiiiiiiiiiiii":{"location":1,"from_webstore":true,"manifest":{"update_url":"https://example.org/u"}}}}}`
	doc, err := chromium.ParsePrefs([]byte(src)) // as the browser's file is read
	if err != nil {
		t.Fatal(err)
	}
	st := snapshot.ReadStore(doc)
	want := map[string]string{extA: "extension", theme: "theme Night", "hhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhh": "edge"}
	if !maps.Equal(st.Installed, want) || !st.Removed[extB] {
		t.Fatalf("%+v", st)
	}
}

// The name the browser shows travels with the id, cleaned; a placeholder is no name.
func TestStoreNames(t *testing.T) {
	long := strings.Repeat("x", 300)
	a, am := storeComputer(t, "chromium")
	installed := map[string]string{extA: snapshot.StoreValue("extension", "Block\u202e \x1b[31m\"it\"\n now"),
		extB: snapshot.StoreValue("extension", "__MSG_extName__"), theme: snapshot.StoreValue("theme", long)}
	set := round(a, am, nil, installed)
	b, bm := storeComputer(t, "chromium")
	man := &snapshot.Manifest{}
	snapshot.SetStoreItems(man, set)
	b.noteShared(bm, man)
	got := map[string]string{}
	for _, it := range b.StoreStatusOf(bm).Items {
		got[it.ID] = it.Name
	}
	want := map[string]string{extA: `Block [31m"it"  now`, extB: "", theme: long[:100]}
	if !maps.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	// a name already listed stays
	round(b, bm, set, nil)
	if after := round(b, bm, set, map[string]string{extA: "extension Autre"}); after[extA] != set[extA] {
		t.Fatalf("renamed: %q", after[extA])
	}
}

// "Started and did not install it" needs a start of a session after the file was written, not merely a browser that
// wrote its files.
func TestStoreNotInstalledNeedsAStart(t *testing.T) {
	b, bm := storeComputer(t, "chromium")
	b.noteShared(bm, &snapshot.Manifest{Prefs: map[string]any{snapshot.StorePref + extA: `"extension"`}})
	if err := b.InstallStoreItems(bm); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	local := filepath.Join(bm.Path, "..", "Local State")
	if err := os.Chtimes(local, later, later); err != nil { // an open browser closing
		t.Fatal(err)
	}
	at := func(when time.Time, kind int) StoreItem {
		t.Helper()
		writeFile(t, filepath.Join(bm.Path, "Preferences"),
			fmt.Sprintf(`{"sessions":{"event_log":[{"type":%d,"time":"%d"}]}}`, kind, (when.Unix()+11644473600)*1000000))
		return b.StoreStatusOf(bm).Items[0]
	}
	before := time.Now().Add(-time.Hour)
	for label, it := range map[string]StoreItem{"nothing": b.StoreStatusOf(bm).Items[0], "started before": at(before, 0), "closed after": at(later, 1)} {
		if it.State != StoreWaiting || it.Why != "" {
			t.Fatalf("%s: %+v", label, it)
		}
	}
	if it := at(later, 0); it.State != StoreByHand || !strings.Contains(it.Why, "did not install it") {
		t.Fatalf("started after: %+v", it)
	}
}

// Where foxsync installs nothing (Windows) the list is shown, and no file is written.
func TestStoreListOnly(t *testing.T) {
	e, m := storeComputer(t, "chromium")
	old := storeInstallable
	t.Cleanup(func() { storeInstallable = old })
	storeInstallable = func() bool { return false }
	e.noteShared(m, &snapshot.Manifest{Prefs: map[string]any{snapshot.StorePref + extA: `"extension"`}})
	if err := e.InstallStoreItems(m); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(storeFile(m.Path, extA)); err == nil {
		t.Fatal("a file was written")
	}
	st := e.StoreStatusOf(m)
	if st == nil || !st.ListOnly || st.Auto || len(st.Items) != 1 || st.Items[0].State != StoreByHand || !strings.Contains(st.Items[0].Why, "does not install") {
		t.Fatalf("%+v", st)
	}
}
