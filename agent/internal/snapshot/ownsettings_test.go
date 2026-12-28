package snapshot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"foxsync/internal/policy"
)

// Every setting a browser registers that travels under its own name (docs/SETTINGS.md, "one browser's own") reaches
// another profile of the same browser: staged from one Preferences file and written into an empty one (DESIGN 119).
func TestOwnSettingsTravelWithinTheBrowser(t *testing.T) {
	pol := policy.Embedded()
	for _, browser := range []string{"chromium", "chrome", "edge", "brave", "vivaldi", "opera", "operagx"} {
		raw, err := os.ReadFile("../policy/testdata/settings/" + browser + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var inv map[string]struct{ Type string }
		if err := json.Unmarshal(raw, &inv); err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(inv))
		for n := range inv {
			if pol.ClassifyChromiumPref(n) == policy.Native {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		doc, set := map[string]any{}, []string{}
	next:
		for _, n := range names {
			parts := strings.Split(n, ".")
			cur := doc
			for _, p := range parts[:len(parts)-1] {
				sub, ok := cur[p].(map[string]any)
				if !ok {
					if cur[p] != nil {
						continue next // one name lies below another that is a value
					}
					sub = map[string]any{}
					cur[p] = sub
				}
				cur = sub
			}
			if cur[parts[len(parts)-1]] == nil {
				cur[parts[len(parts)-1]] = true
				set = append(set, n)
			}
		}
		src, dst := t.TempDir(), t.TempDir()
		b, _ := json.Marshal(doc)
		for dir, content := range map[string][]byte{src: b, dst: []byte("{}")} {
			if err := os.WriteFile(filepath.Join(dir, "Preferences"), content, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		st, err := StageChromium(src, t.TempDir(), pol, StageOpts{})
		if err != nil {
			t.Fatal(err)
		}
		prefsOf := map[string]any{}
		for n, v := range st.Prefs[policy.Native] {
			prefsOf[n] = v
		}
		st.Cleanup()
		if _, err := MaterialiseChromium(ApplyInput{ProfileDir: dst, Pol: pol, Layers: map[string]*Manifest{policy.Native: {V: ManifestVersionChromeAll, Fam: FamChromium, Prefs: prefsOf}}}); err != nil {
			t.Fatal(err)
		}
		out, _ := os.ReadFile(filepath.Join(dst, "Preferences"))
		var got map[string]any
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		arrived := 0
		var missing []string
		for _, n := range set {
			var cur any = got
			for _, p := range strings.Split(n, ".") {
				m, _ := cur.(map[string]any)
				cur = m[p]
			}
			if cur == true {
				arrived++
			} else {
				missing = append(missing, n)
			}
		}
		t.Logf("%s: %d own settings, %d tried, %d arrived", browser, len(names), len(set), arrived)
		if len(missing) > 0 {
			t.Errorf("%s: did not arrive: %v", browser, missing[:min(len(missing), 8)])
		}
	}
}
