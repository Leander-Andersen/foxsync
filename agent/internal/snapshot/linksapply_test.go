package snapshot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

// tree is every file below dir with its content.
func tree(dir string) (out string) {
	_ = filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			out += strings.TrimPrefix(p, dir) + "=" + string(b) + "\n"
		}
		return nil
	})
	return out
}

// Nothing is written or removed through a link; what would have been is reported as not received.
func TestApplyGoesThroughNoLink(t *testing.T) {
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	src := fakeProfile(t)
	st, err := Stage(src, t.TempDir(), policy.Embedded())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	blobs, ms := map[string][]byte{}, map[string]*Manifest{}
	for target, layer := range map[string]string{policy.Common: "common", policy.Native: "firefox"} {
		m, refs, err := BuildLayer(st, layer, target, keys)
		if err != nil {
			t.Fatal(err)
		}
		ms[target] = m
		for _, r := range refs {
			b, err := r.Read()
			if err != nil {
				t.Fatal(err)
			}
			blobs[r.ID] = b
		}
	}
	for _, rel := range []string{"chrome", "user.js", "extensions", "extensions.json", "storage", "storage/default", linkUUID, linkUUID + "/idb", "prefs.js"} {
		for _, emptied := range []bool{false, true} { // the snapshot has the files, or has removed them
			dir := fakeProfile(t)
			// other content than the snapshot's, and a file that only this computer has
			for _, f := range []string{"chrome/userChrome.css", "user.js", "chrome/own.css", linkUUID + "/idb/own.txt"} {
				wr(t, dir, f, "own", 0o600)
			}
			target := linkAway(t, dir, rel)
			apply := ms
			if emptied {
				c, n := *ms[policy.Common], *ms[policy.Native]
				c.Files, c.Extensions, n.Files = map[string]FileEntry{}, nil, map[string]FileEntry{}
				apply = map[string]*Manifest{policy.Common: &c, policy.Native: &n}
			}
			before := tree(target)
			if fi, _ := os.Stat(target); !fi.IsDir() {
				b, _ := os.ReadFile(target)
				before = string(b)
			}
			res, err := Materialise(ApplyInput{ProfileDir: dir, Pol: policy.Embedded(), Layers: apply,
				Blob: func(id string) ([]byte, error) { return blobs[id], nil }})
			if err != nil {
				t.Fatalf("%s: %v", rel, err)
			}
			after := tree(target)
			if fi, _ := os.Stat(target); !fi.IsDir() {
				b, _ := os.ReadFile(target)
				after = string(b)
			}
			if after != before {
				t.Fatalf("%s (removed %v): changed through the link:\n%s\nwas:\n%s", rel, emptied, after, before)
			}
			if fi, err := os.Lstat(filepath.Join(dir, rel)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("%s: the link is gone: %v", rel, err)
			}
			if !emptied && len(res.KeptPaths) == 0 {
				t.Fatalf("%s: nothing reported as not received", rel)
			}
		}
	}
}
