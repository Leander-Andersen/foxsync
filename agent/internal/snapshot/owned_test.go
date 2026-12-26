package snapshot

import (
	"bytes"
	"strings"
	"testing"
)

const (
	uiOld = `{"placements":{"nav-bar":["back-button"]},"currentVersion":24,"newElementCount":3}`
	uiNew = `{"placements":{"nav-bar":["back-button"]},"currentVersion":28,"newElementCount":3}`
)

func TestOwnedPref(t *testing.T) {
	const name = "browser.uiCustomization.state"
	if !SamePref(name, uiOld, uiNew) || SamePref("other", uiOld, uiNew) || SamePref(name, uiOld, strings.Replace(uiNew, "back-button", "home-button", 1)) {
		t.Fatal("comparison")
	}
	moved := `{"placements":{"nav-bar":["home-button"]},"currentVersion":24,"newElementCount":2}`
	got := keepOwnPref(name, uiNew, moved).(string)
	if got != `{"currentVersion":28,"newElementCount":3,"placements":{"nav-bar":["home-button"]}}` {
		t.Fatal(got)
	}
}

// What a second start adds to the bookkeeping lists is no change; an apply keeps what this profile had noted.
func TestOwnedToolbarBookkeeping(t *testing.T) {
	const name = "browser.uiCustomization.state"
	a := `{"placements":{},"seen":["developer-button"],"dirtyAreaCache":["nav-bar"]}`
	b := `{"placements":{},"seen":["developer-button"],"dirtyAreaCache":["nav-bar","TabsToolbar"]}`
	if !SamePref(name, a, b) {
		t.Fatal("comparison")
	}
	in := `{"placements":{"nav-bar":[]},"seen":["ai-window-toggle"],"dirtyAreaCache":["nav-bar"]}`
	got := keepOwnPref(name, b, in).(string)
	if got != `{"dirtyAreaCache":["nav-bar","TabsToolbar"],"placements":{"nav-bar":[]},"seen":["ai-window-toggle","developer-button"]}` {
		t.Fatal(got)
	}
}

func TestOwnedSearchFields(t *testing.T) {
	doc := func(channel, engine, hash, saved string) []byte {
		return toMozLz4([]byte(`{"version":14,"engines":[{"name":"` + strings.Repeat("e", 600) + `"}],"metaData":{"channel":"` + channel +
			`","defaultEngineId":"` + engine + `","defaultEngineIdHash":"` + hash + `","useSavedOrder":` + saved + `}}`))
	}
	const rel = "search.json.mozlz4"
	a, b := OwnedCanon(rel, doc("esr", "g", "h1", "false")), OwnedCanon(rel, doc("default", "g", "h2", "false"))
	if a == nil || !bytes.Equal(a, b) || bytes.Equal(a, OwnedCanon(rel, doc("esr", "other", "h1", "false"))) {
		t.Fatal("comparison")
	}
	// a browser closed soon after its start has not written the field yet: off, empty and absent are the same
	short := toMozLz4([]byte(strings.Replace(string(mustMozLz4(t, doc("esr", "g", "h1", "false"))), `,"useSavedOrder":false`, "", 1)))
	if !bytes.Equal(a, OwnedCanon(rel, short)) || bytes.Equal(a, OwnedCanon(rel, doc("esr", "g", "h1", "true"))) || !bytes.Equal(OwnedCanon(rel, doc("esr", "", "", "false")), OwnedCanon(rel, toMozLz4([]byte(`{"version":14,"engines":[{"name":"`+strings.Repeat("e", 600)+`"}],"metaData":{}}`)))) {
		t.Fatal("a field that is off or empty is a difference")
	}
	// this profile keeps its channel, and its hash while the engine is the same
	got, _ := unMozLz4(keepOwnFile(rel, doc("esr", "g", "mine", "false"), doc("default", "g", "theirs", "true")))
	want, _ := unMozLz4(doc("esr", "g", "mine", "true"))
	if !bytes.Equal(OwnedCanon(rel, toMozLz4(got)), OwnedCanon(rel, toMozLz4(want))) || !bytes.Contains(got, []byte(`"channel":"esr"`)) || !bytes.Contains(got, []byte(`"mine"`)) {
		t.Fatal(string(got))
	}
	got, _ = unMozLz4(keepOwnFile(rel, doc("esr", "g", "mine", "false"), doc("default", "other", "theirs", "false")))
	if !bytes.Contains(got, []byte(`"theirs"`)) {
		t.Fatal("another engine comes with its own hash", string(got))
	}
}

func mustMozLz4(t *testing.T, b []byte) []byte {
	t.Helper()
	js, ok := unMozLz4(b)
	if !ok {
		t.Fatal("not mozLz4")
	}
	return js
}
