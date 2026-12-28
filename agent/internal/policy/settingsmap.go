package policy

import (
	_ "embed"
	"encoding/json"
	"slices"
)

// The settings map (DESIGN section 119), made by agent/scripts/settingsmap/settingsmap.py from what the browsers
// register. A translation is one choice that browsers keep under different names; "mapped" lists the names of their own
// that several browsers have, with the browsers that have them.

// Translation is one choice: Shared is its name in the common layer, Local the name each browser keeps it under.
type Translation struct {
	Shared string            `json:"shared"`
	What   string            `json:"what"`
	Local  map[string]string `json:"local"`
}

//go:embed settings_map.json
var settingsMapJSON []byte

var settingsMap = func() (m struct {
	Translations []Translation       `json:"translations"`
	Mapped       map[string][]string `json:"mapped"`
}) {
	if err := json.Unmarshal(settingsMapJSON, &m); err != nil {
		panic("settings_map.json: " + err.Error())
	}
	return m
}()

// Translations lists what the browser keeps under a name of its own.
func Translations(browser string) []Translation {
	var out []Translation
	for _, t := range settingsMap.Translations {
		if t.Local[browser] != "" {
			out = append(out, t)
		}
	}
	return out
}

// MappedHere says whether name is a setting of this browser that it shares with other browsers through the mapped layer.
func MappedHere(browser, name string) bool { return slices.Contains(settingsMap.Mapped[name], browser) }

// HasMapped says whether the browser takes part in the mapped layer at all.
func HasMapped(browser string) bool {
	for _, b := range settingsMap.Mapped {
		if slices.Contains(b, browser) {
			return true
		}
	}
	return false
}

// LayerNames lists the layers a profile of the browser has: common, its own and, where it takes part, the mapped one.
func LayerNames(browser string) []string {
	if HasMapped(browser) {
		return []string{"common", browser, Mapped}
	}
	return []string{"common", browser}
}
