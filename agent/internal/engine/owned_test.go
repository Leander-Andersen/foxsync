package engine

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const searchFile = "search.json.mozlz4"

// browserWrote is what a browser of its own kind leaves: a toolbar layout and the search settings.
func (r addonRig) browserWrote(dev, button string, version int, channel string) {
	m := r.ma
	if dev == "B" {
		m = r.mb
	}
	state, _ := json.Marshal(fmt.Sprintf(`{"placements":{"nav-bar":["%s"]},"currentVersion":%d,"newElementCount":3}`, button, version))
	uuids, _ := json.Marshal(`{"` + addonID + `":"` + addonUUID[dev] + `"}`)
	writePrefs(r.t, m, `"browser.uiCustomization.state", `+string(state), `"extensions.webextensions.uuids", `+string(uuids))
	js := `{"version":14,"engines":[],"metaData":{"channel":"` + channel + `","useSavedOrder":false}}`
	b := binary.LittleEndian.AppendUint32([]byte("mozLz40\x00"), uint32(len(js)))
	b = append(b, 0xf0, byte(len(js)-15))
	wrPW(r.t, m.Path, searchFile, string(append(b, js...)))
}

func (r addonRig) has(dev string, wants ...string) {
	all := rdPW(r.path(dev, ""), "prefs.js") + rdPW(r.path(dev, ""), searchFile)
	for _, w := range wants {
		if !strings.Contains(all, w) {
			r.t.Fatalf("%s lacks %s: %s", dev, w, all)
		}
	}
}

func TestFieldsTheBrowserOwns(t *testing.T) {
	for _, older := range []bool{false, true} {
		t.Run(map[bool]string{false: "this agent", true: "beside an older agent"}[older], func(t *testing.T) {
			r := newAddonRig(t)
			_ = os.RemoveAll(filepath.Join(filepath.Dir(r.path("A", r.db("A"))), "1.files"))
			r.browserWrote("A", "back-button", 24, "esr")
			r.browserWrote("B", "back-button", 24, "esr")
			r.sync("A")
			r.sync("B")
			r.sync("A")
			r.has("B", `back-button`, `"channel":"esr"`)
			// B's browser writes its own
			r.browserWrote("B", "back-button", 28, "default")
			if older { // an agent that uploads that: taken once, never sent back
				t.Setenv("FOXSYNC_TEST", "1")
				t.Setenv("FOXSYNC_TEST_OWNED_AS_IS", "1")
				r.sync("B")
				t.Setenv("FOXSYNC_TEST_OWNED_AS_IS", "")
				r.sync("A")
			} else {
				r.idle("B")
				r.idle("A")
			}
			r.has("A", `currentVersion\":24`, `"channel":"esr"`)
			r.idle("A")
			r.idle("B")
			// a real change arrives, the browser's own fields stay
			r.browserWrote("A", "home-button", 24, "esr")
			r.sync("A")
			r.sync("B")
			r.has("B", `home-button`, `currentVersion\":28`)
			r.has("B", `"channel":"default"`)
			r.idle("B")
			r.idle("A")
		})
	}
}
