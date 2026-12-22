package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/policy"
	"foxsync/internal/state"
)

// policySyncingUnknownFiles is the policy of an agent from before only named files synced.
func policySyncingUnknownFiles(t *testing.T) *policy.Policy {
	t.Helper()
	b := strings.Replace(string(policy.EmbeddedBytes()), `"target": "exclude",
      "comment": "unknown files`, `"target": "native",
      "comment": "unknown files`, 1)
	p, err := policy.Parse([]byte(b))
	if err != nil || p.ClassifyFile("made-up.db").Target != policy.Native {
		t.Fatal("old policy:", err)
	}
	return p
}

func putFile(t *testing.T, m state.Mapping, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(m.Path, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, m state.Mapping, name, content string) {
	t.Helper()
	if b, err := os.ReadFile(filepath.Join(m.Path, name)); err != nil || string(b) != content {
		t.Fatalf("%s: %q %v, want %q", name, b, err, content)
	}
}

// Files that are not named any more stay in the snapshot as they are (an older agent reads their absence as a
// deletion), stay on every disk, and make no conflict: open entries about them go with one commit.
func TestFilesThatStopSyncing(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	cur, old := testPolicy(), policySyncingUnknownFiles(t)
	r.a.Pol, r.b.Pol = old, old
	putFile(t, r.ma, "made-up.db", "base")
	putFile(t, r.mb, "made-up.db", "base")
	syncBoth(t, r)
	syncBoth(t, r)
	putFile(t, r.ma, "made-up.db", "from-a")
	putFile(t, r.mb, "made-up.db", "from-b")
	syncBoth(t, r)
	if n := len(r.open(t, r.b)); n != 1 {
		t.Fatalf("setup: %d entries", n)
	}
	native := func() string { return r.ms.heads[r.ma.LogicalID+"/firefox"] }
	had := func() bool {
		_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "firefox", native())
		if err != nil {
			t.Fatal(err)
		}
		_, ok := man.Files["made-up.db"]
		return ok
	}

	r.a.Pol = cur
	putFile(t, r.ma, "made-up.db", "only-mine")
	before := native()
	for range 2 { // the first round takes the head over, the second drops the entry from it
		if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	once := native()
	if once == before || len(r.open(t, r.a)) != 0 || !had() {
		t.Fatalf("head moved %v, entries %v, still listed %v", once != before, r.open(t, r.a), had())
	}
	wantFile(t, r.ma, "made-up.db", "only-mine")
	r.b.Pol = cur
	syncBoth(t, r)
	syncBoth(t, r)
	if native() != once || len(r.open(t, r.b)) != 0 || !had() {
		t.Fatalf("not quiet: moved %v, entries %v", native() != once, r.open(t, r.b))
	}
	wantFile(t, r.ma, "made-up.db", "only-mine")
	if b, _ := os.ReadFile(filepath.Join(r.mb.Path, "made-up.db")); len(b) == 0 {
		t.Fatal("deleted on B")
	}
	// a restore neither writes it nor removes it
	putFile(t, r.ma, "made-up.db", "only-mine")
	if _, err := r.a.RestoreProfile(r.ctx, r.ma, RestoreOpts{}); err != nil {
		t.Fatal(err)
	}
	wantFile(t, r.ma, "made-up.db", "only-mine")
}

// The plain push of the computer that uploaded the file keeps listing it too.
func TestUnsyncedFileIsCarriedByAPush(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	r.a.Pol = policySyncingUnknownFiles(t)
	putFile(t, r.ma, "made-up.db", "base")
	if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
		t.Fatal(out.Err)
	}
	r.a.Pol = testPolicy()
	putFile(t, r.ma, "made-up.db", "changed")
	putFile(t, r.ma, "xulstore.json", "{}") // a change of the same layer
	head := r.ms.heads[r.ma.LogicalID+"/firefox"]
	if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
		t.Fatal(out.Err)
	}
	now := r.ms.heads[r.ma.LogicalID+"/firefox"]
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "firefox", now)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := man.Files["made-up.db"]; now == head || !ok || e.Size != int64(len("base")) {
		t.Fatalf("moved %v, listed %v %+v", now != head, ok, e)
	}
}
