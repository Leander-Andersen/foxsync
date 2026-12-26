package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/state"
)

func putText(t *testing.T, root, rel, s string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fileText(root, rel string) string {
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return "ERR " + err.Error()
	}
	return string(b)
}

func syncRig(t *testing.T, r *stickRig, devices ...string) {
	t.Helper()
	for _, d := range devices {
		e, m := r.a, r.ma
		if d == "B" {
			e, m = r.b, r.mb
		}
		if o := e.syncProfile(r.ctx, m); o.Err != nil {
			t.Fatalf("%s: %v", d, o.Err)
		}
	}
}

// moveAndLink moves rel out of the profile (to a dotfiles folder, say) and links it back.
func moveAndLink(t *testing.T, m state.Mapping, rel string) (target string) {
	t.Helper()
	target = filepath.Join(t.TempDir(), "dotfiles")
	if err := os.Rename(filepath.Join(m.Path, rel), target); err != nil {
		t.Fatal(err)
	}
	if !trySymlink(t, target, filepath.Join(m.Path, rel)) {
		t.Skip("no symlinks here")
	}
	return target
}

func unlink(t *testing.T, m state.Mapping, rel, target string) {
	t.Helper()
	if err := os.Remove(filepath.Join(m.Path, rel)); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(target, filepath.Join(m.Path, rel)); err != nil {
		t.Fatal(err)
	}
}

// A synced folder that becomes a link is not a deletion, however much it holds; a real folder there again syncs as usual.
func TestSyncedFolderBecomesALink(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	for rel, s := range map[string]string{"chrome/userChrome.css": "v1", "chrome/sub/a.css": "a", "chrome/sub/b.css": "b", "user.js": "// one"} {
		putText(t, r.ma.Path, rel, s)
	}
	syncRig(t, r, "A", "B")
	dot := moveAndLink(t, r.ma, "chrome")
	syncRig(t, r, "A", "B")
	for _, rel := range []string{"chrome/userChrome.css", "chrome/sub/a.css", "chrome/sub/b.css"} {
		if got := fileText(r.mb.Path, rel); strings.HasPrefix(got, "ERR") {
			t.Errorf("B lost %s: %s", rel, got)
		}
	}
	// B changes one file and removes another: A gets neither through its link
	putText(t, r.mb.Path, "chrome/userChrome.css", "v2 from B")
	if err := os.Remove(filepath.Join(r.mb.Path, "chrome/sub/b.css")); err != nil {
		t.Fatal(err)
	}
	syncRig(t, r, "B", "A", "A", "B")
	if got := fileText(dot, "userChrome.css"); got != "v1" {
		t.Errorf("written through the link: %q", got)
	}
	if got := fileText(dot, "sub/b.css"); got != "b" {
		t.Errorf("removed through the link: %q", got)
	}
	if got := fileText(r.mb.Path, "chrome/userChrome.css"); got != "v2 from B" {
		t.Errorf("A's stale version went out: %q", got)
	}
	// the folder is a real one again, with what it held all along: A receives, and sends nothing stale
	unlink(t, r.ma, "chrome", dot)
	syncRig(t, r, "A", "A", "B")
	for side, m := range map[string]state.Mapping{"A": r.ma, "B": r.mb} {
		if got := fileText(m.Path, "chrome/userChrome.css"); got != "v2 from B" {
			t.Errorf("%s: userChrome.css %q", side, got)
		}
		if got := fileText(m.Path, "chrome/sub/b.css"); !strings.HasPrefix(got, "ERR") {
			t.Errorf("%s: the removed file came back: %q", side, got)
		}
	}
	putText(t, r.ma.Path, "chrome/userChrome.css", "v3 from A")
	syncRig(t, r, "A", "B")
	if got := fileText(r.mb.Path, "chrome/userChrome.css"); got != "v3 from A" {
		t.Errorf("a later change does not arrive: %q", got)
	}
}

// A link below a synced folder.
func TestLinkBelowASyncedFolder(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	putText(t, r.ma.Path, "chrome/userChrome.css", "v1")
	putText(t, r.ma.Path, "chrome/sub/a.css", "a")
	syncRig(t, r, "A", "B")
	moveAndLink(t, r.ma, "chrome/sub")
	putText(t, r.ma.Path, "chrome/userChrome.css", "v2")
	syncRig(t, r, "A", "B")
	if got := fileText(r.mb.Path, "chrome/sub/a.css") + fileText(r.mb.Path, "chrome/userChrome.css"); got != "av2" {
		t.Errorf("B: %q", got)
	}
}

// A computer with a linked folder still receives everything else, and does not back the profile up again and again.
func TestLinkedFolderDoesNotBlockTheSync(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	outside := t.TempDir()
	if !trySymlink(t, outside, filepath.Join(r.mb.Path, "chrome")) {
		t.Skip("no symlinks here")
	}
	putText(t, r.ma.Path, "chrome/userChrome.css", "/* mine */")
	setK(t, r.ma, "new", 0)
	syncRig(t, r, "A", "B")
	if got := fileText(r.mb.Path, "prefs.js"); !strings.Contains(got, `"new"`) {
		t.Errorf("the settings did not arrive: %q", got)
	}
	backups := func() int {
		ents, _ := os.ReadDir(r.b.St.BackupDir())
		return len(ents)
	}
	n := backups()
	syncRig(t, r, "B", "B", "B")
	if got := backups(); got != n {
		t.Errorf("syncs with nothing to do made %d more backups", got-n)
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("written through the link: %v", ents)
	}
	syncRig(t, r, "A")
	if got := fileText(r.ma.Path, "chrome/userChrome.css"); got != "/* mine */" {
		t.Errorf("A: %q", got)
	}
}
