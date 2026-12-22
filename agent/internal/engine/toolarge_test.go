package engine

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file that is there but cannot be staged (too large, or a list that cannot be parsed) is left out of the snapshot
// with the base's entry kept: it is never uploaded as removed.
func TestAFileThatCannotBeStagedIsNotUploadedAsRemoved(t *testing.T) {
	grow := func(rel string) func(t *testing.T, profile string) {
		return func(t *testing.T, profile string) {
			p := filepath.Join(profile, filepath.FromSlash(rel))
			if _, err := os.Stat(p); err != nil {
				t.Fatal(err)
			}
			if err := os.Truncate(p, 513<<20); err != nil { // sparse: the size is checked before anything is read
				t.Fatal(err)
			}
		}
	}
	garble := func(t *testing.T, profile string) {
		if err := os.WriteFile(filepath.Join(profile, "extensions.json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	noXPI := func(t *testing.T, profile string) {
		if err := os.Remove(filepath.Join(profile, "extensions", fzExt+".xpi")); err != nil {
			t.Fatal(err)
		}
	}
	for name, spoil := range map[string]func(*testing.T, string){
		"a file":                   grow("notes/all.txt"),
		"a database":               grow("content-prefs.sqlite"),
		"an extension's package":   grow("extensions/" + fzExt + ".xpi"),
		"an extension's file":      grow(fzUdir + "keep-all.json"),
		"the extension list":       grow("extensions.json"),
		"a garbled extension list": garble,
		"a missing package":        noXPI,
		"a missing extension list": func(t *testing.T, profile string) {
			if err := os.Remove(filepath.Join(profile, "extensions.json")); err != nil {
				t.Fatal(err)
			}
		},
		"the settings file": grow("prefs.js"),
		"an unreadable setting": func(t *testing.T, profile string) {
			p := filepath.Join(profile, "prefs.js")
			b, err := os.ReadFile(p)
			line := `user_pref("fz.all", "w0");`
			if err != nil || !strings.Contains(string(b), line) {
				t.Fatal(err, string(b))
			}
			write := strings.Replace(string(b), line, `user_pref("fz.all", oops);`, 1)
			if err := os.WriteFile(p, []byte(write), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newFzWorld(t)
			a, b := w.d[0], w.d[1]
			before := w.read(b)
			spoil(t, a.m.Path)
			w.write(a, fzItemNamed("css-all"), "w9") // something real to upload as well
			if o := a.e.SyncProfile(w.ctx, a.m); o.Err != nil || o.Conflict != nil {
				t.Fatal(o.Err, o.Conflict)
			}
			if o := b.e.SyncProfile(w.ctx, b.m); o.Err != nil || o.Conflict != nil {
				t.Fatal(o.Err, o.Conflict)
			}
			want := maps.Clone(before)
			want["css-all"] = "w9"
			if got := w.read(b); !maps.Equal(got, want) {
				t.Fatalf("the other computer lost something:\n%v\nwant\n%v", got, want)
			}
		})
	}
}

func fzItemNamed(name string) fzItem {
	for _, it := range fzItems {
		if it.name == name {
			return it
		}
	}
	panic(name)
}
