package chromium

import (
	"strings"
	"testing"
)

const samplePrefs = `{
 "bookmark_bar":{"show_on_all_tabs":true},
 "homepage":"https://example.org/",
 "browser":{"show_home_button":true,"theme":{"color_scheme2":2}},
 "profile":{"content_settings":{"exceptions":{"cookies":{"https://example.org:443,*":{"last_modified":"1.3441205177886578e+16","setting":1}},"popups":{}}},
            "default_content_setting_values":{"popups":2}},
 "weird":{"a.b":{"c%d":[1,2,{"x":1.0}]}},
 "extensions":{"settings":{"abcdefghijklmnopabcdefghijklmnop":{"state":1}}},
 "protection":{"macs":{"homepage":"AA","homepage_encrypted_hash":"BB","browser":{"show_home_button":"CC"},"extensions":{"settings":{"abcdefghijklmnopabcdefghijklmnop":"DD"}}},"super_mac":"EE"}
}`

func TestFlattenKeepsNumbersAndEscapes(t *testing.T) {
	doc, err := ParsePrefs([]byte(samplePrefs))
	if err != nil {
		t.Fatal(err)
	}
	flat := Flatten(doc)
	if flat["bookmark_bar.show_on_all_tabs"] != "true" || flat["homepage"] != `"https://example.org/"` {
		t.Fatalf("%v", flat)
	}
	if got := flat["profile.content_settings.exceptions.cookies.https://example%2Eorg:443,*.last_modified"]; got != `"1.3441205177886578e+16"` {
		t.Fatalf("dotted key / string: %q", got)
	}
	if got := flat["weird.a%2Eb.c%25d"]; got != `[1,2,{"x":1.0}]` {
		t.Fatalf("array leaf must keep number text: %q", got)
	}
	if _, ok := flat["profile.content_settings.exceptions.popups"]; ok {
		t.Fatal("empty dictionaries are not settings")
	}
	// round trip
	back := map[string]any{}
	if err := ApplySettings(back, flat, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := Marshal(back)
	doc2, err := ParsePrefs(b)
	if err != nil {
		t.Fatal(err)
	}
	f2 := Flatten(doc2)
	if len(f2) != len(flat) {
		t.Fatalf("%d != %d", len(f2), len(flat))
	}
	for k, v := range flat {
		if f2[k] != v {
			t.Fatalf("%s: %q != %q", k, f2[k], v)
		}
	}
	if !strings.Contains(string(b), `"x":1.0`) {
		t.Fatalf("a double must stay a double: %s", b)
	}
}

func TestTrackedNamesComeFromTheFilesOwnMACs(t *testing.T) {
	doc, _ := ParsePrefs([]byte(samplePrefs))
	tr := TrackedNames(doc)
	for _, n := range []string{"homepage", "browser.show_home_button", "extensions.settings.abcdefghijklmnopabcdefghijklmnop"} {
		if !tr[n] {
			t.Errorf("%s should be tracked: %v", n, tr)
		}
	}
	if !Tracked(tr, "extensions.settings.abcdefghijklmnopabcdefghijklmnop.state") {
		t.Error("below a tracked setting")
	}
	if Tracked(tr, "bookmark_bar.show_on_all_tabs") || Tracked(tr, "browser.theme.color_scheme2") {
		t.Error("untracked settings must not count")
	}
}

func TestApplySettingsSetsRemovesAndPrunes(t *testing.T) {
	doc, _ := ParsePrefs([]byte(samplePrefs))
	err := ApplySettings(doc, map[string]string{"bookmark_bar.show_on_all_tabs": "false", "new.deep.key": `"v"`}, []string{"browser.theme.color_scheme2"})
	if err != nil {
		t.Fatal(err)
	}
	f := Flatten(doc)
	if f["bookmark_bar.show_on_all_tabs"] != "false" || f["new.deep.key"] != `"v"` {
		t.Fatalf("%v", f)
	}
	if _, ok := f["browser.theme.color_scheme2"]; ok {
		t.Fatal("not removed")
	}
	if b, _ := doc["browser"].(map[string]any); b == nil || b["show_home_button"] != true {
		t.Fatal("a sibling must stay")
	}
	if _, ok := doc["browser"].(map[string]any)["theme"]; ok {
		t.Fatal("the emptied dictionary must go")
	}
	if doc["protection"] == nil {
		t.Fatal("protection touched")
	}
	if err := ApplySettings(doc, map[string]string{"x": "{not json"}, nil); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}
