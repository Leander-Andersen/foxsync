package prefs

import (
	"reflect"
	"testing"
)

const sample = `// Mozilla User Preferences
/* block
   comment */
user_pref("browser.startup.homepage", "https://example.org/a;b");
user_pref("a.int", 42);
user_pref("a.neg", -7);
user_pref("a.bool", true);
user_pref("a.off", false);
user_pref("esc.str", "line1\nline2\t\"q\" back\\slash é \x41 😀");
user_pref("waterfox.thing", 'single');
user_pref("broken.one", 1.5e);
# hash comment
user_pref("after.broken", "ok");
`

func TestParse(t *testing.T) {
	m, skipped, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	want := Map{
		"browser.startup.homepage": "https://example.org/a;b",
		"a.int":                    int64(42),
		"a.neg":                    int64(-7),
		"a.bool":                   true,
		"a.off":                    false,
		"esc.str":                  "line1\nline2\t\"q\" back\\slash é A \U0001F600",
		"waterfox.thing":           "single",
		"after.broken":             "ok",
	}
	if !reflect.DeepEqual(m, want) {
		t.Fatalf("got %#v\nwant %#v", m, want)
	}
	if skipped != 1 {
		t.Fatalf("skipped=%d", skipped)
	}
}

func TestRoundTrip(t *testing.T) {
	m, _, _ := Parse([]byte(sample))
	out := Serialise(m)
	m2, skipped, err := Parse(out)
	if err != nil || skipped != 0 {
		t.Fatalf("err=%v skipped=%d", err, skipped)
	}
	if !reflect.DeepEqual(m, m2) {
		t.Fatalf("round trip mismatch:\n%#v\n%#v", m, m2)
	}
	if string(Serialise(m2)) != string(out) {
		t.Fatal("serialisation not stable")
	}
}

func TestControlCharsRoundTrip(t *testing.T) {
	m := Map{"x": "a\x01b\r\n\\\"", "y": int64(0)}
	m2, _, _ := Parse(Serialise(m))
	if !reflect.DeepEqual(m, m2) {
		t.Fatalf("%#v != %#v", m, m2)
	}
}
