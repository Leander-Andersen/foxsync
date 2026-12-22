package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/paths"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

func changeTimesFixture(t *testing.T) (*Engine, state.Mapping, string) {
	t.Helper()
	home := t.TempDir()
	profile := filepath.Join(home, "p.default")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(profile, "prefs.js"), []byte("// x\n"), 0o600)
	st := &state.State{Env: paths.Env{Home: home, ConfigDir: filepath.Join(home, "cfg"), DataDir: filepath.Join(home, "data")}}
	return &Engine{St: st}, state.Mapping{Path: profile, LogicalID: "01HZZZZZZZZZZZZZZZZZZZZZZZ"}, profile
}

// The exact scenario of the review: the merge decided nothing new but the head lacks nothing either is a skip; a
// genuinely new losing value is an entry and must be committed even when the content equals the head.
func TestNothingToCommit(t *testing.T) {
	t.Parallel()
	man := &snapshot.Manifest{V: 2, Layer: "common", Prefs: map[string]any{"p": int64(7)}}
	raw, _ := man.Marshal()
	same := append([]byte(nil), raw...)
	if !nothingToCommit(raw, same, nil) {
		t.Fatal("same content and nothing new: skip")
	}
	fresh := []snapshot.ConflictEntry{{Kind: "pref", Key: "p", Other: json.RawMessage("5")}}
	if nothingToCommit(raw, same, fresh) {
		t.Fatal("a new losing value was dropped without a record")
	}
}

// A value keeps its date through the computer's later, unrelated pushes: the base carries it.
func TestChangeTimesAreCarriedForwardWhileTheValueStaysTheSame(t *testing.T) {
	t.Parallel()
	e, m, _ := changeTimesFixture(t)
	at := time.Now().Unix() - 5000
	base := &snapshot.Manifest{
		Prefs:      map[string]any{"p": int64(1), "gone": int64(1), "old": int64(1)},
		ChangedAt:  map[string]int64{"pref:p": at, "pref:gone": at + 10, "look": at + 20, "pref:old": at - 100*24*3600},
		Extensions: map[string]*snapshot.ExtRecord{},
		Look:       &snapshot.Look{ThemeID: "t"},
	}
	man := &snapshot.Manifest{Prefs: map[string]any{"p": int64(1), "old": int64(1), "other": int64(9)}, Look: &snapshot.Look{ThemeID: "t"}}
	got := e.changeTimes(m, "common", man, base)
	if got["pref:p"] != at || got["look"] != at+20 {
		t.Fatalf("dates of unchanged values were lost: %v", got)
	}
	if got["pref:old"] != at-100*24*3600 {
		t.Fatalf("a date older than 90 days was dropped (the remote's push stamp would beat it): %v", got)
	}
	if _, has := got["pref:gone"]; has && got["pref:gone"] == at+10 {
		t.Fatalf("a removed value kept its old date: %v", got)
	}
	if got["pref:other"] == 0 {
		t.Fatalf("a new value is dated: %v", got)
	}
}

// An add-on is dated by its settings: another mtime, its stored data or the dates every computer writes are no change.
func TestAddOnDateFollowsItsSettingsOnly(t *testing.T) {
	t.Parallel()
	e, m, _ := changeTimesFixture(t)
	rec := func(update string, mtime int64, active string) *snapshot.ExtRecord {
		return &snapshot.ExtRecord{
			Entry: map[string]json.RawMessage{"updateDate": json.RawMessage(update), "active": json.RawMessage(active)},
			XPI:   &snapshot.FileEntry{MTime: mtime, Size: 1, Chunks: []string{"c"}},
		}
	}
	base := &snapshot.Manifest{Extensions: map[string]*snapshot.ExtRecord{"a@x": rec("1", 10, "true")}}
	man := &snapshot.Manifest{Extensions: map[string]*snapshot.ExtRecord{"a@x": rec("2", 99, "true")}}
	if got := e.changeTimes(m, "common", man, base); got["extension:a@x"] != 0 {
		t.Fatalf("a date field and an mtime made the add-on look changed: %v", got)
	}
	man.Extensions["a@x"] = rec("2", 99, "false")
	if got := e.changeTimes(m, "common", man, base); got["extension:a@x"] == 0 {
		t.Fatalf("a changed setting is dated: %v", got)
	}
}

func TestChangeTimesFileGoesWithTheLink(t *testing.T) {
	t.Parallel()
	e, m, _ := changeTimesFixture(t)
	base := &snapshot.Manifest{Prefs: map[string]any{"p": int64(1)}}
	e.changeTimes(m, "common", &snapshot.Manifest{Prefs: map[string]any{"p": int64(2)}}, base)
	if _, ok := e.St.LoadChangeTimes(m.Key()); !ok {
		t.Fatal("no stamp file written")
	}
	e.St.DropChangeTimes(m.Key())
	if _, ok := e.St.LoadChangeTimes(m.Key()); ok {
		t.Fatal("the stamp file stayed after the profile was unlinked")
	}
}
