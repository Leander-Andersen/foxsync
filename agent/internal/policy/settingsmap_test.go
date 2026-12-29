package policy

// The settings map against what the browsers register (testdata/settings, made by scripts/settingsmap). After a new
// inventory or a changed rule: UPDATE=1 go test -run SettingsMap ./internal/policy/ writes the mapped names of
// settings_map.json and docs/SETTINGS.md anew; read the difference before committing it.

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

var settingsBrowsers = []string{"chromium", "chrome", "edge", "brave", "vivaldi", "opera", "operagx", "firefox", "waterfox"}

const chromiumCount = 7

type settingDef struct {
	Type    string          `json:"type"`
	Default json.RawMessage `json:"default"`
	Options []any           `json:"options"`
}

func inventories(t *testing.T) map[string]map[string]settingDef {
	t.Helper()
	out := map[string]map[string]settingDef{}
	for _, b := range settingsBrowsers {
		raw, err := os.ReadFile("testdata/settings/" + b + ".json")
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]settingDef{}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(b, err)
		}
		out[b] = m
	}
	return out
}

// whyBlocked names the rule that keeps a setting of the Chromium family from being synced.
func whyBlocked(p *Policy, name string) string {
	if p.ClassifyChromiumPref(name) != Exclude {
		return ""
	}
	l := strings.ToLower(name)
	if ChromiumActs(l) {
		return "does something to data: deletes, sends or consents, so it is chosen on each computer"
	}
	if !HardExcludedChromiumPref(name) {
		if r, _ := firstRule(p.chromiumRules(), "pref", name); r != nil && r.Target == Exclude {
			return "noise: changes by itself or is state (policy rule `" + r.glob + "`)"
		}
		return ""
	}
	for _, pre := range hardChromiumPrefs {
		if l == pre || strings.HasPrefix(l, pre+".") || (strings.HasSuffix(pre, "_") && strings.HasPrefix(l, pre)) {
			switch first, _, _ := strings.Cut(pre, "."); first {
			case "protection", "homepage", "homepage_is_newtabpage", "browser", "session", "default_search_provider", "default_search_provider_data", "search_provider_overrides", "extensions", "pinned_tabs", "prefs", "safebrowsing", "schedule_to_flush_to_disk", "media":
				if pre != "browser.window_placement" && pre != "browser.app_window_placement" && pre != "browser.edge_sync" {
					return "protected by the browser against outside changes"
				}
			}
			switch pre {
			case "browser.window_placement", "browser.app_window_placement", "intl.app_locale", "download.default_directory", "savefile", "selectfile", "printing", "proxy", "devtools":
				return "belongs to this computer"
			case "foxsync":
				return "foxsync's own"
			}
			return "account, secret, money or personal data (`" + pre + "`)"
		}
	}
	if strings.Contains(l, "search_provider") {
		return "protected by the browser against outside changes"
	}
	for _, w := range nameWords(name) {
		if chromiumSecretWords[w] {
			return "name says secret, identifier, path, window or statistic (`" + w + "`)"
		}
	}
	return "name holds an identifier or a site address"
}

// derivedMapped: a name of a vendor's own that several browsers of the family register, which travels.
func derivedMapped(p *Policy, inv map[string]map[string]settingDef) map[string][]string {
	local := map[string]bool{}
	for _, t := range settingsMap.Translations {
		for _, n := range t.Local {
			local[n] = true
		}
	}
	have := map[string][]string{}
	types := map[string]map[string]bool{}
	for _, b := range settingsBrowsers[:chromiumCount] {
		for n, d := range inv[b] {
			if local[n] || p.ClassifyChromiumPref(n) != Native {
				continue
			}
			have[n] = append(have[n], b)
			if types[n] == nil {
				types[n] = map[string]bool{}
			}
			if d.Type != "" {
				types[n][kindOf(d.Type)] = true
			}
		}
	}
	for n, b := range have {
		if len(b) < 2 || len(types[n]) > 1 { // another type is another meaning
			delete(have, n)
		}
	}
	return have
}

func kindOf(t string) string {
	switch t {
	case "integer", "int", "number", "double", "enum":
		return "number"
	case "dictionary", "dict":
		return "dict"
	case "file_path", "filepath":
		return "string"
	}
	return t
}

func TestSettingsMapMapped(t *testing.T) {
	p, inv := Embedded(), inventories(t)
	want := derivedMapped(p, inv)
	if os.Getenv("UPDATE") != "" {
		m := settingsMap
		m.Mapped = want
		b, _ := json.MarshalIndent(m, "", " ")
		if err := os.WriteFile("settings_map.json", append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		settingsMap = m
		return
	}
	got, _ := json.Marshal(settingsMap.Mapped)
	w, _ := json.Marshal(want)
	if string(got) != string(w) {
		t.Fatalf("settings_map.json is out of date: %d mapped names, the inventory gives %d", len(settingsMap.Mapped), len(want))
	}
}

func TestSettingsMapTranslations(t *testing.T) {
	p, inv := Embedded(), inventories(t)
	for _, tr := range settingsMap.Translations {
		if p.ClassifyChromiumPref(tr.Shared) != Common {
			t.Errorf("%s: the shared name is not one the common layer carries", tr.Shared)
		}
		for b, n := range tr.Local {
			if p.ClassifyChromiumPref(n) != Native {
				t.Errorf("%s in %s: %s is not a setting of the browser's own that travels", tr.Shared, b, n)
			}
			if d, ok := inv[b][n]; !ok || kindOf(d.Type) != "boolean" { // all translations so far are switches
				t.Errorf("%s in %s: %s is not a registered switch (%q)", tr.Shared, b, n, d.Type)
			}
		}
	}
}

func TestSettingsMapFreed(t *testing.T) {
	p := Embedded()
	for n := range chromiumFreed {
		if why := whyBlocked(p, n); why != "" {
			t.Errorf("%s is listed as freed and still blocked: %s", n, why)
		}
	}
}

func settingsDoc(p *Policy, inv map[string]map[string]settingDef) string {
	var out strings.Builder
	all := func(from, to int) []string {
		m := map[string]bool{}
		for _, b := range settingsBrowsers[from:to] {
			for n := range inv[b] {
				m[n] = true
			}
		}
		s := make([]string, 0, len(m))
		for n := range m {
			s = append(s, n)
		}
		sort.Strings(s)
		return s
	}
	in := func(name string, from, to int) []string {
		var b []string
		for _, x := range settingsBrowsers[from:to] {
			if _, ok := inv[x][name]; ok {
				b = append(b, x)
			}
		}
		return b
	}
	local := map[string]bool{}
	for _, t := range settingsMap.Translations {
		for _, n := range t.Local {
			local[n] = true
		}
	}
	groups := map[string][]string{}
	add := func(g, row string) { groups[g] = append(groups[g], row) }
	for _, n := range all(0, chromiumCount) {
		who := strings.Join(in(n, 0, chromiumCount), " ")
		switch p.ClassifyChromiumPref(n) {
		case Common:
			add("family", fmt.Sprintf("| `%s` | %s |", n, who))
		case Exclude:
			add("never", fmt.Sprintf("| `%s` | %s | %s |", n, who, whyBlocked(p, n)))
		default:
			switch {
			case len(settingsMap.Mapped[n]) > 0:
				add("some", fmt.Sprintf("| `%s` | %s |", n, strings.Join(settingsMap.Mapped[n], " ")))
			case local[n]:
			default:
				add("one", fmt.Sprintf("| `%s` | %s |", n, who))
			}
		}
	}
	for _, n := range all(chromiumCount, len(settingsBrowsers)) {
		who := strings.Join(in(n, chromiumCount, len(settingsBrowsers)), " ")
		switch target := p.ClassifyPref(n); target {
		case Exclude:
			why := "belongs to this computer, changes by itself or is state (policy rule)"
			if HardExcludedPref(n) {
				why = "account or sync data"
			}
			add("fxnever", fmt.Sprintf("| `%s` | %s | %s |", n, who, why))
		case Native:
			add("fxown", fmt.Sprintf("| `%s` | %s |", n, who))
		default:
			add("fx", fmt.Sprintf("| `%s` | %s |", n, who))
		}
	}
	out.WriteString(`# Which browsers share which setting

Generated from what the browsers register in their own settings pages (DESIGN section 119); do not edit by hand:
` + "`UPDATE=1 go test -run SettingsMap ./internal/policy/`" + `. Listed are the settings a person can choose. Chrome-family
settings that a page does not register travel too where nothing blocks them. The Firefox family and the Chrome family
do not share settings.

## One choice under different names

| What | Shared as | Also |
|---|---|---|
`)
	for _, t := range settingsMap.Translations {
		var l []string
		for b, n := range t.Local {
			l = append(l, b+": `"+n+"`")
		}
		sort.Strings(l)
		fmt.Fprintf(&out, "| %s | `%s` | %s |\n", t.What, t.Shared, strings.Join(l, ", "))
	}
	for _, s := range []struct{ key, title, head string }{
		{"family", "Chrome family: shared by every browser of the family", "| Setting | Registered by |\n|---|---|"},
		{"some", "Chrome family: shared between the browsers that have it", "| Setting | Shared between |\n|---|---|"},
		{"one", "Chrome family: one browser's own (shared between your computers with that browser)", "| Setting | Browser |\n|---|---|"},
		{"never", "Chrome family: never synced", "| Setting | Registered by | Why |\n|---|---|---|"},
		{"fx", "Firefox and Waterfox: shared between both", "| Setting | Registered by |\n|---|---|"},
		{"fxown", "Firefox or Waterfox: that browser's own", "| Setting | Registered by |\n|---|---|"},
		{"fxnever", "Firefox and Waterfox: never synced", "| Setting | Registered by | Why |\n|---|---|---|"},
	} {
		fmt.Fprintf(&out, "\n## %s (%d)\n\n%s\n%s\n", s.title, len(groups[s.key]), s.head, strings.Join(groups[s.key], "\n"))
	}
	observed := map[string][]string{} // what the run with the real browsers saw (scripts/e2e-settingsmap-browsers.sh)
	raw, err := os.ReadFile("testdata/observed.json")
	if err == nil {
		err = json.Unmarshal(raw, &observed)
	}
	if err != nil {
		panic(err)
	}
	titles := make([]string, 0, len(observed))
	for t := range observed {
		titles = append(titles, t)
	}
	sort.Strings(titles)
	out.WriteString("\n# Firefox and the Chrome family\n\nNothing is shared between them yet. Never matched, being unequal: the font sizes (Firefox keeps them per writing\nsystem, Chromium for all pages) and spell checking (Firefox checks only multi-line fields at its value 1,\nChromium all).\n")
	out.WriteString("\n# Seen with the real browsers\n\nLimits that the tables above do not show: listed to share, and yet not (everywhere) arriving.\n")
	for _, t := range titles {
		fmt.Fprintf(&out, "\n## %s (%d)\n\n", t, len(observed[t]))
		for _, n := range observed[t] {
			fmt.Fprintf(&out, "- `%s`\n", n)
		}
	}
	return out.String()
}

func TestSettingsMapDoc(t *testing.T) {
	doc := settingsDoc(Embedded(), inventories(t))
	const f = "../../../docs/SETTINGS.md"
	if os.Getenv("UPDATE") != "" {
		if err := os.WriteFile(f, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if have, err := os.ReadFile(f); err != nil || string(have) != doc {
		t.Fatal("docs/SETTINGS.md is out of date")
	}
}
