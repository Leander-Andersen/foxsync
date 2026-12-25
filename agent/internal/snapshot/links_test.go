package snapshot

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

const linkUUID = "storage/default/moz-extension+++aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"

// linkAway moves rel out of the profile and puts a link in its place.
func linkAway(t *testing.T, dir, rel string) (target string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	target = filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(p, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Skip("no symlinks here:", err)
	}
	return target
}

func layers(t *testing.T, dir string, base map[string]*Manifest) (map[string]*Manifest, *Staged) {
	t.Helper()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	st, err := Stage(dir, t.TempDir(), policy.Embedded())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Cleanup)
	out := map[string]*Manifest{}
	for target, layer := range map[string]string{policy.Common: "common", policy.Native: "firefox"} {
		m, _, err := BuildLayer(st, layer, target, keys)
		if err != nil {
			t.Fatal(err)
		}
		st.CarryDeferred(m, base[target], target)
		out[target] = m
	}
	return out, st
}

// entries lists what the manifests hold: files, add-ons and add-on storage.
func entries(ms map[string]*Manifest) (out []string) {
	for _, m := range ms {
		for rel := range m.Files {
			out = append(out, rel)
		}
		for id, r := range m.Extensions {
			out = append(out, "ext "+id)
			for k := range r.Storage {
				out = append(out, "ext "+id+" "+k)
			}
		}
	}
	slices.Sort(out)
	return out
}

func TestLinkKeepsTheEntriesBehindIt(t *testing.T) {
	for _, rel := range []string{"chrome", "chrome/userChrome.css", "user.js", "extensions", "extensions/a@b.xpi", "extensions.json",
		"storage", "storage/default", linkUUID, linkUUID + "/idb", linkUUID + "/idb/x.sqlite"} {
		t.Run(rel, func(t *testing.T) {
			dir := fakeProfile(t)
			base, _ := layers(t, dir, nil)
			linkAway(t, dir, rel)
			now, st := layers(t, dir, base)
			if got, want := entries(now), entries(base); !slices.Equal(got, want) {
				t.Fatalf("entries\n got %v\nwant %v", got, want)
			}
			said := strings.Join(append(st.SkippedFor(policy.Common), st.SkippedFor(policy.Native)...), "\n")
			if !strings.Contains(said, "skipped "+rel+": not synced (it is a link") {
				t.Fatalf("the link is not listed: %q", said)
			}
			// a real folder or file there again syncs as before
			p := filepath.Join(dir, filepath.FromSlash(rel))
			target, _ := os.Readlink(p)
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(target, p); err != nil {
				t.Fatal(err)
			}
			again, st2 := layers(t, dir, base)
			if len(st2.Deferred) != 0 || !slices.Equal(entries(again), entries(base)) {
				t.Fatalf("after the link was replaced: %+v %v", st2.Deferred, entries(again))
			}
		})
	}
}

// A link where nothing is synced is nobody's business.
func TestLinkOfExcludedPathIsSilent(t *testing.T) {
	dir := fakeProfile(t)
	for _, rel := range []string{"cache2", "sessionstore-backups", "storage/default/https+++example.com", "logins.json", "other.txt"} {
		if _, err := os.Lstat(filepath.Join(dir, rel)); err != nil {
			wr(t, dir, rel, "x", 0o600)
		}
		linkAway(t, dir, rel)
	}
	_, st := layers(t, dir, nil)
	if len(st.Deferred) != 0 {
		t.Fatalf("listed: %+v", st.Deferred)
	}
}

// Without the settings or bookmarks a round would read as their removal, so it fails instead.
func TestLinkedSettingsFileFailsTheRound(t *testing.T) {
	for _, rel := range []string{"prefs.js", "places.sqlite"} {
		dir := fakeProfile(t)
		linkAway(t, dir, rel)
		if _, err := Stage(dir, t.TempDir(), policy.Embedded()); err == nil || !strings.Contains(err.Error(), rel+" is a link") {
			t.Fatalf("%s: %v", rel, err)
		}
	}
}

func TestLinkedProfileFolderIsWalked(t *testing.T) {
	dir := fakeProfile(t)
	base, _ := layers(t, dir, nil)
	link := filepath.Join(t.TempDir(), "p.default")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	now, _ := layers(t, link, nil)
	if !slices.Equal(entries(now), entries(base)) {
		t.Fatalf("through the link: %v", entries(now))
	}
}
