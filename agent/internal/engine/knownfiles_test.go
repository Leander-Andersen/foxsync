package engine

import (
	"fmt"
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

func nativeHead(r *stickRig) string { return r.ms.heads[r.ma.LogicalID+"/firefox"] }

func listed(t *testing.T, r *stickRig, name string) bool {
	t.Helper()
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "firefox", nativeHead(r))
	if err != nil {
		t.Fatal(err)
	}
	_, ok := man.Files[name]
	return ok
}

func syncOne(t *testing.T, r *stickRig, e *Engine, m state.Mapping) {
	t.Helper()
	if out := e.SyncProfile(r.ctx, m); out.Err != nil {
		t.Fatal(out.Err)
	}
}

// joined: A pushed, B took A's profile.
func joined(t *testing.T, r *stickRig) {
	t.Helper()
	syncOne(t, r, r.a, r.ma)
	if _, err := r.b.RestoreProfile(r.ctx, r.mb, RestoreOpts{}); err != nil {
		t.Fatal(err)
	}
	syncBoth(t, r)
}

// A file that stops syncing leaves the snapshot with one commit, with the open entries about it. It stays on every
// disk, also on a computer whose base still lists it, and nothing is a deletion or a conflict.
func TestFilesThatStopSyncing(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	cur, old := testPolicy(), policySyncingUnknownFiles(t)
	r.a.Pol, r.b.Pol = old, old
	putFile(t, r.ma, "made-up.db", "base")
	joined(t, r)
	putFile(t, r.ma, "made-up.db", "from-a")
	putFile(t, r.mb, "made-up.db", "from-b")
	syncBoth(t, r)
	if n := len(r.open(t, r.b)); n != 1 {
		t.Fatalf("setup: %d entries", n)
	}
	r.a.Pol = cur
	putFile(t, r.ma, "made-up.db", "only-mine")
	for range 2 {
		syncOne(t, r, r.a, r.ma)
	}
	once := nativeHead(r)
	if len(r.open(t, r.a)) != 0 || listed(t, r, "made-up.db") {
		t.Fatalf("entries %v, still listed %v", r.open(t, r.a), listed(t, r, "made-up.db"))
	}
	r.b.Pol = cur
	for range 3 {
		syncBoth(t, r)
	}
	if nativeHead(r) != once {
		t.Fatal("more than one commit")
	}
	wantFile(t, r.ma, "made-up.db", "only-mine")
	if b, _ := os.ReadFile(filepath.Join(r.mb.Path, "made-up.db")); len(b) == 0 {
		t.Fatal("deleted on B")
	}
	if _, err := r.a.RestoreProfile(r.ctx, r.ma, RestoreOpts{}); err != nil {
		t.Fatal(err)
	}
	wantFile(t, r.ma, "made-up.db", "only-mine")
}

// A computer that joins never gets a file that is not synced. A later policy that names it must not read that as a
// deletion, whether the file changed on the other computer since or not.
func TestNamedLaterIsNoDeletion(t *testing.T) {
	t.Parallel()
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint("changed=", changed), func(t *testing.T) {
			r := newStickRig(t)
			old := policySyncingUnknownFiles(t)
			r.a.Pol = old
			putFile(t, r.ma, "made-up.db", "v1")
			syncOne(t, r, r.a, r.ma)
			r.a.Pol, r.b.Pol = testPolicy(), testPolicy()
			if _, err := r.b.RestoreProfile(r.ctx, r.mb, RestoreOpts{}); err != nil { // the head still lists it
				t.Fatal(err)
			}
			content := "v1"
			if changed {
				content = "months of work"
				putFile(t, r.ma, "made-up.db", content)
			}
			r.a.Pol, r.b.Pol = old, old
			for range 2 {
				syncBoth(t, r)
			}
			wantFile(t, r.ma, "made-up.db", content)
			wantFile(t, r.mb, "made-up.db", content)
		})
	}
}

// Addresses in a database an older agent uploaded leave the next snapshot.
func TestSecretFilesLeaveTheSnapshot(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	r.a.Pol = policySyncingUnknownFiles(t)
	names := []string{"notificationstore.json", "networkGeolocationCache.json", "made-up.db"}
	for _, n := range names {
		putFile(t, r.ma, n, "private")
	}
	syncOne(t, r, r.a, r.ma)
	r.a.Pol = testPolicy()
	putFile(t, r.ma, "xulstore.json", "{}")
	syncOne(t, r, r.a, r.ma)
	for _, n := range names {
		if listed(t, r, n) {
			t.Errorf("%s still listed", n)
		}
	}
	for _, n := range []string{"autofill.db", "autofill.db-wal", "lockstore.keys.sqlite", "synced-tabs.db", "credentialstate.sqlite"} {
		if !policy.HardExcluded(n) || policySyncingUnknownFiles(t).ClassifyFile(n).Target != policy.Exclude {
			t.Errorf("%s: a server policy could ask for it", n)
		}
	}
}

// browser.migration.version goes along for a profile that has none, and is otherwise nobody's business.
func TestMigrationVersionOnlySeedsAProfile(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	const name = "browser.migration.version"
	write := func(m state.Mapping, lines ...string) {
		writePrefs(t, m, append([]string{`"k", "orig"`, `"shared.pref", "1"`}, lines...)...)
	}
	write(r.ma, `"`+name+`", 175`, `"x", "1"`)
	syncOne(t, r, r.a, r.ma)
	write(r.mb)
	if _, err := r.b.RestoreProfile(r.ctx, r.mb, RestoreOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := prefsText(t, r.mb); !strings.Contains(got, name+`", 175`) {
		t.Fatalf("a joining profile has no version:\n%s", got)
	}
	syncBoth(t, r)
	head := r.head()
	write(r.ma, `"`+name+`", 185`, `"x", "1"`)
	write(r.mb, `"`+name+`", 180`, `"x", "1"`)
	syncBoth(t, r)
	syncBoth(t, r)
	if r.head() != head || len(r.open(t, r.a)) != 0 {
		t.Fatalf("a version alone: commit %v, entries %v", r.head() != head, r.open(t, r.a))
	}
	write(r.ma, `"`+name+`", 185`, `"x", "2"`) // something else changes: both sides changed it too
	write(r.mb, `"`+name+`", 180`, `"x", "1"`, `"y", "1"`)
	syncBoth(t, r)
	syncBoth(t, r)
	for m, want := range map[state.Mapping]string{r.ma: "185", r.mb: "180"} {
		if got := prefsText(t, m); !strings.Contains(got, name+`", `+want) || len(r.open(t, r.a)) != 0 {
			t.Fatalf("own version %s not kept (entries %v):\n%s", want, r.open(t, r.a), got)
		}
	}
}
