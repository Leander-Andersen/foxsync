package snapshot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/policy"
)

// A setting that does something to data (policy/chromium_acts.txt) is never staged, never written from another
// computer and never removed; what an older agent stored of it stays stored (DESIGN section 119).
func TestActingSettingsStayOnTheirComputer(t *testing.T) {
	pol := policy.Embedded()
	raw, err := os.ReadFile("../policy/chromium_acts.txt")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, n := range strings.Split(string(raw), "\n") {
		if n = strings.TrimSpace(n); n != "" && !strings.HasPrefix(n, "#") {
			names = append(names, n)
		}
	}
	names = append(names, "browser.clear_data_on_exit.cookies", "browser.clear_data.cookies_on_exit",
		"contextual_tasks.share_open_tabs_every_thread", "contextual_cueing.chrome_suggestions_settings",
		"vivaldi.something.clear_on_close", "newbrowser.ai.send_page", "newbrowser.tos_accepted")
	values := map[string]string{
		"profile.default_content_setting_values.cookies":       "4",
		"profile.default_content_setting_values.geolocation":   "1",
		"profile.default_content_setting_values.notifications": "1",
	}
	for _, n := range names {
		values[n] = "true"
	}
	doc := func(string) string { // a Preferences file holding every one of them
		d := map[string]any{}
	next:
		for n, v := range values {
			parts := strings.Split(n, ".")
			cur := d
			for _, p := range parts[:len(parts)-1] {
				if cur[p] == nil {
					cur[p] = map[string]any{}
				}
				sub, ok := cur[p].(map[string]any)
				if !ok {
					continue next
				}
				cur = sub
			}
			if cur[parts[len(parts)-1]] == nil {
				cur[parts[len(parts)-1]] = json.RawMessage(v)
			}
		}
		b, _ := json.Marshal(d)
		return string(b)
	}
	full := doc("") // once: which of two names that cannot both be there wins is not fixed
	src, dst := t.TempDir(), t.TempDir()
	write := func(dir, content string) {
		if err := os.WriteFile(filepath.Join(dir, "Preferences"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(src, full)
	st, err := StageChromium(src, t.TempDir(), pol, StageOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	for _, layer := range st.Prefs {
		for n := range layer {
			if _, ours := values[n]; ours {
				t.Errorf("staged: %s = %s", n, layer[n])
			}
		}
	}
	stored := map[string]any{}
	for n, v := range values {
		stored[n] = v
	}
	apply := func() string {
		in := ApplyInput{ProfileDir: dst, Pol: pol, Layers: map[string]*Manifest{
			policy.Common: {V: ManifestVersionChromeAll, Fam: FamChromium, Prefs: stored},
			policy.Native: {V: ManifestVersionChromeAll, Fam: FamChromium, Prefs: stored}}}
		if _, err := MaterialiseChromium(in); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(dst, "Preferences"))
		return string(b)
	}
	write(dst, "{}")
	if got := apply(); got != "{}" {
		t.Errorf("written from another computer: %s", got)
	}
	stored = map[string]any{}
	write(dst, full)
	if got := apply(); got != full {
		t.Errorf("removed or changed here: %s", got)
	}
	if n := "search.suggest_enabled"; pol.ClassifyChromiumPref(n) == policy.Exclude {
		t.Errorf("%s travelled since the first list and stays travelling", n)
	}
	// what an older agent stored is carried on
	man := &Manifest{}
	base := &Manifest{Prefs: map[string]any{"browser.clear_data.cookies_on_exit": "true", "glic.tab_context_enabled": "true"}}
	st.CarryChromiumPrefs(man, base, policy.Common)
	if len(man.Prefs) != 2 {
		t.Errorf("the stored values were dropped: %v", man.Prefs)
	}
}
