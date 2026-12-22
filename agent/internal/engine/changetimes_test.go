package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/paths"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// The time of a change is when this computer first saw the value with its content; a browser rewriting prefs.js (a new
// mtime, the same content) and a restore that writes the synced state back change nothing.
func TestChangeTimesFollowContentNotFiles(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	profile := filepath.Join(home, "p.default")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	prefsJS := filepath.Join(profile, "prefs.js")
	os.WriteFile(prefsJS, []byte("// x\n"), 0o600)
	st := &state.State{Env: paths.Env{Home: home, ConfigDir: filepath.Join(home, "cfg"), DataDir: filepath.Join(home, "data")}}
	e := &Engine{St: st}
	m := state.Mapping{Path: profile, LogicalID: "01HZZZZZZZZZZZZZZZZZZZZZZZ"}
	base := &snapshot.Manifest{Prefs: map[string]any{"a": int64(1), "b": int64(1)}}
	man := func(a int64) *snapshot.Manifest {
		return &snapshot.Manifest{Prefs: map[string]any{"a": a, "b": int64(1)}}
	}
	old := time.Now().Add(-3 * time.Hour)
	os.Chtimes(prefsJS, old, old)
	t1 := e.changeTimes(m, "common", man(2), base)
	if t1["pref:a"] == 0 || t1["pref:b"] != 0 {
		t.Fatalf("only the changed pref is dated: %v", t1)
	}
	if d := time.Now().Unix() - t1["pref:a"]; d < 3*3600-5 {
		t.Fatalf("an old change found on the first run is dated by the file (3 h ago), got %d s ago", d)
	}
	// the browser closes and rewrites prefs.js: new mtime, same content
	now := time.Now()
	os.Chtimes(prefsJS, now, now)
	time.Sleep(1100 * time.Millisecond)
	if t2 := e.changeTimes(m, "common", man(2), base); t2["pref:a"] != t1["pref:a"] {
		t.Fatalf("a rewritten file moved the date: %d -> %d", t1["pref:a"], t2["pref:a"])
	}
	// the value really changes: new date
	if t3 := e.changeTimes(m, "common", man(3), base); t3["pref:a"] <= t1["pref:a"] {
		t.Fatalf("a changed value kept its old date: %v", t3)
	}
	// back to the base: forgotten, nothing is dated (a restore of the synced state is no local change)
	if t4 := e.changeTimes(m, "common", man(1), base); len(t4) != 0 {
		t.Fatalf("a value equal to the base is dated: %v", t4)
	}
	// no base: nothing is dated per value (the merge dates both sides by their stamps)
	if t5 := e.changeTimes(m, "common", man(2), nil); t5 != nil {
		t.Fatalf("no base: %v", t5)
	}
}
