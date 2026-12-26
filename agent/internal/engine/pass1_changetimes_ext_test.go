package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/state"
)

// The change-time state is lost between a resolution and the next merge. An add-on setting is dated by the mtime of
// extensions.json, which the browser keeps rewriting, so the stale value must be capped like a pref (it is a listed loser).
func setFoo(t *testing.T, m state.Mapping, v string, age time.Duration) {
	p := filepath.Join(m.Path, "extensions.json")
	b, _ := os.ReadFile(p)
	s := string(b)
	if i := strings.Index(s, `"foo":"`); i >= 0 {
		j := strings.Index(s[i+7:], `"`)
		s = s[:i] + `"foo":"` + v + `"` + s[i+7+j+1:]
	} else {
		s = strings.Replace(s, `"active":true`, `"active":true,"foo":"`+v+`"`, 1)
	}
	_ = os.WriteFile(p, []byte(s), 0o644)
	at := time.Now().Add(-age)
	_ = os.Chtimes(p, at, at)
}

func extFoo(t *testing.T, r *stickRig) string {
	hm := headMan(t, r)
	if x := hm.Extensions["ext1@example.org"]; x != nil {
		return string(x.Entry["foo"])
	}
	return "none"
}

func TestLostChangeTimesDoNotLetStaleExtensionSettingBeatDecision(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	writeAddon(t, r.ma, false)
	setFoo(t, r.ma, "base", 1000*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	writeAddon(t, r.mb, false)
	setFoo(t, r.mb, "base", 1000*time.Second)
	for _, l := range layersOf(r.ma) {
		if s, _ := r.a.St.Base(r.ma.Key(), l.Name); s != "" {
			_ = r.b.St.SetBase(r.mb.Key(), l.Name, s)
		}
	}
	setFoo(t, r.ma, "fromA", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setFoo(t, r.mb, "fromB", 200*time.Second)
	p := filepath.Join(r.mb.Path, "extensions.json")
	release := holdProfileOpen(t, r.mb.Path)
	defer release()
	res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil)
	t.Logf("B push %v %v", res[0].Status, err)
	cv := r.open(t, r.a)
	if len(cv) != 1 {
		t.Fatalf("setup: %d conflicts", len(cv))
	}
	t.Logf("head before resolve foo=%s", extFoo(t, r))
	if _, err := r.a.ResolveConflicts(r.ctx, r.ma.LogicalID, "common", cv[0].Snapshot, map[string]string{cv[0].ID: "keep_current"}); err != nil {
		t.Fatal(err)
	}
	want := extFoo(t, r)
	r.b.St.DropFoldedAll(r.mb.Key())
	r.b.St.DropChangeTimes(r.mb.Key())
	time.Sleep(2100 * time.Millisecond)
	now := time.Now().Add(-time.Second)
	_ = os.Chtimes(p, now, now)
	for i := 0; i < 2; i++ {
		out := r.b.syncProfile(r.ctx, r.mb)
		t.Logf("round %d err=%v", i, out.Err)
		if got := extFoo(t, r); got != want {
			t.Errorf("round %d: stale value won: %s want %s", i, got, want)
		}
		if n := len(r.open(t, r.b)); n != 0 {
			t.Errorf("round %d: %d open", i, n)
		}
	}
}
