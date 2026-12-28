package snapshot

import (
	"fmt"
	"runtime"
	"strings"

	"foxsync/internal/policy"
)

// Extensions and themes from a browser's store (design 112). Only their ids travel, in the shared layer of the
// encrypted data: one setting per item that no browser has ("foxsync.store.<id>" = the kind), so they merge one by one
// and are never written into a Preferences file (the policy does not know them). Extension files and data are not read.

// StorePref starts the name of such a setting.
const StorePref = "foxsync.store."

// The kinds of store items.
const (
	StoreExtension = "extension"
	StoreTheme     = "theme"
	StoreEdge      = "edge" // an extension of Edge's own store
)

// storeRead is off where the ids are not kept in Preferences or were not measured.
var storeRead = runtime.GOOS == "linux"

// ValidStoreID says whether id can be an extension's: 32 letters a to p. Nothing else ever becomes a file name.
func ValidStoreID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "abcdefghijklmnop") == ""
}

// StoreState is what a profile's Preferences say about store items.
type StoreState struct {
	Installed map[string]string // id -> kind
	Removed   map[string]bool   // ids the person removed; the browser does not install those from a file again
}

// ReadStore picks the store installs out of a parsed Preferences document: what the person got from a store (not what
// came with the browser, was set by a policy or loaded from a folder). Of the themes only the one in use.
func ReadStore(doc map[string]any) StoreState {
	st := StoreState{Installed: map[string]string{}, Removed: map[string]bool{}}
	ext, _ := doc["extensions"].(map[string]any)
	list, _ := ext["external_uninstalls"].([]any)
	for _, v := range list {
		if id, ok := v.(string); ok && ValidStoreID(id) {
			st.Removed[id] = true
		}
	}
	theme, _ := ext["theme"].(map[string]any)
	active, _ := theme["id"].(string)
	settings, _ := ext["settings"].(map[string]any)
	for id, v := range settings {
		e, _ := v.(map[string]any)
		loc := fmt.Sprint(e["location"]) // a json.Number as the browser's file is parsed
		// 1: installed by the person; 6: by an External Extensions file
		if !ValidStoreID(id) || (loc != "1" && loc != "6") || e["was_installed_by_default"] == true || e["was_installed_by_oem"] == true {
			continue
		}
		man, _ := e["manifest"].(map[string]any)
		url, _ := man["update_url"].(string)
		switch _, isTheme := man["theme"]; {
		case strings.HasPrefix(url, "https://edge.microsoft.com/"):
			st.Installed[id] = StoreEdge
		case e["from_webstore"] != true || (url != "" && url != "https://clients2.google.com/service/update2/crx"):
		case isTheme || id == active:
			if id == active {
				st.Installed[id] = StoreTheme
			}
		default:
			st.Installed[id] = StoreExtension
		}
	}
	return st
}

// StoreItems lists the store items of a layer's settings (id -> kind).
func StoreItems(m map[string]any) map[string]string {
	out := map[string]string{}
	for name, v := range m {
		id, ok := strings.CutPrefix(name, StorePref)
		kind, _ := v.(string)
		kind = strings.Trim(kind, `"`)
		if ok && ValidStoreID(id) && (kind == StoreExtension || kind == StoreTheme || kind == StoreEdge) {
			out[id] = kind
		}
	}
	return out
}

// SetStoreItems replaces the store items of a manifest.
func SetStoreItems(man *Manifest, items map[string]string) {
	for name := range man.Prefs {
		if strings.HasPrefix(name, StorePref) {
			delete(man.Prefs, name)
		}
	}
	for id, kind := range items {
		if man.Prefs == nil {
			man.Prefs = map[string]any{}
		}
		man.Prefs[StorePref+id] = `"` + kind + `"`
	}
}

// StoreReadable says whether this system's store installs are read and set up.
func StoreReadable() bool { return storeRead }

func (s *Staged) stageStore(doc map[string]any) {
	if !storeRead {
		return
	}
	st := ReadStore(doc)
	s.Store = &st
	for id, kind := range st.Installed {
		s.Prefs[policy.Common][StorePref+id] = `"` + kind + `"`
	}
}
