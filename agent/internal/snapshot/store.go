package snapshot

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	"foxsync/internal/chromium"
	"foxsync/internal/fsutil"
	"foxsync/internal/policy"
	"maps"
	"path/filepath"
)

// Extensions and themes from a browser's store (design 112). Their ids and shown names travel, in the shared layer of
// the encrypted data: one setting per item that no browser has ("foxsync.store.<id>" = "<kind> <name>"), so they merge
// one by one and are never written into a Preferences file (the policy does not know them). Extension files and data
// are not read.

// StorePref starts the name of such a setting.
const StorePref = "foxsync.store."

// The kinds of store items.
const (
	StoreExtension = "extension"
	StoreTheme     = "theme"
	StoreEdge      = "edge" // an extension of Edge's own store
)

// storeRead is off where the list cannot be read. On Windows it is listed only: foxsync installs nothing there (that
// would take the registry), and the browser keeps what is installed in Secure Preferences, which is only ever read.
var (
	storeRead    = runtime.GOOS == "linux" || runtime.GOOS == "windows"
	storeInstall = runtime.GOOS == "linux"
	storeSecure  = runtime.GOOS == "windows"
)

// StoreInstallable says whether foxsync sets up installs on this system.
func StoreInstallable() bool { return storeInstall }

// StoreDoc is what ReadStore reads for the profile in dir: its Preferences (doc), with the list of installed extensions
// from Secure Preferences where the browser keeps it there.
func StoreDoc(dir string, doc map[string]any) map[string]any {
	if !storeSecure {
		return doc
	}
	b, err := fsutil.ReadIfThere(filepath.Join(dir, "Secure Preferences"))
	if err != nil || b == nil {
		return doc
	}
	secure, err := chromium.ParsePrefs(b)
	if err != nil {
		return doc
	}
	return mergeExtensions(doc, secure)
}

// mergeExtensions overlays secure's "extensions" on a copy of doc.
func mergeExtensions(doc, secure map[string]any) map[string]any {
	more, _ := secure["extensions"].(map[string]any)
	out, ext := maps.Clone(doc), map[string]any{}
	if have, ok := doc["extensions"].(map[string]any); ok {
		maps.Copy(ext, have)
	}
	maps.Copy(ext, more)
	out["extensions"] = ext
	return out
}

// ValidStoreID says whether id can be an extension's: 32 letters a to p. Nothing else ever becomes a file name.
func ValidStoreID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "abcdefghijklmnop") == ""
}

// maxStoreName is the longest name kept, in characters.
const maxStoreName = 100

// cleanStoreName makes a name fit to be kept and shown: no control or direction characters, one line, not too long. A
// message placeholder is no name.
func cleanStoreName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsGraphic(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if strings.HasPrefix(name, "__MSG_") {
		return ""
	}
	if r := []rune(name); len(r) > maxStoreName {
		name = strings.TrimSpace(string(r[:maxStoreName]))
	}
	return name
}

// StoreValue is an item's kind and name in one text; SplitStoreValue takes it apart again.
func StoreValue(kind, name string) string {
	if name = cleanStoreName(name); name != "" {
		return kind + " " + name
	}
	return kind
}

// SplitStoreValue: see StoreValue.
func SplitStoreValue(v string) (kind, name string) {
	kind, name, _ = strings.Cut(v, " ")
	return kind, name
}

// StoreState is what a profile's Preferences say about store items.
type StoreState struct {
	Installed map[string]string // id -> StoreValue
	Removed   map[string]bool   // ids the person removed; the browser does not install those from a file again
	OwnTheme  bool              // the profile has a theme or a colour of its own
	Started   int64             // when the browser last started a session with this profile (Unix seconds; 0 = not known)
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
	st.OwnTheme = active != "" || ownColour(doc)
	st.Started = lastStart(doc)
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
		// the name as the browser shows it: it keeps the manifest with the messages already put in
		name, _ := man["name"].(string)
		switch _, isTheme := man["theme"]; {
		case strings.HasPrefix(url, "https://edge.microsoft.com/"):
			st.Installed[id] = StoreValue(StoreEdge, name)
		case e["from_webstore"] != true || (url != "" && url != "https://clients2.google.com/service/update2/crx"):
		case isTheme || id == active:
			if id == active {
				st.Installed[id] = StoreValue(StoreTheme, name)
			}
		default:
			st.Installed[id] = StoreValue(StoreExtension, name)
		}
	}
	return st
}

// lastStart reads the newest "session started" line of the profile's own log (sessions.event_log, type 0).
func lastStart(doc map[string]any) int64 {
	sessions, _ := doc["sessions"].(map[string]any)
	log, _ := sessions["event_log"].([]any)
	var last int64
	for _, v := range log {
		e, _ := v.(map[string]any)
		t, _ := strconv.ParseInt(fmt.Sprint(e["time"]), 10, 64) // microseconds since 1601
		if fmt.Sprint(e["type"]) == "0" && t/1000000-11644473600 > last {
			last = t/1000000 - 11644473600
		}
	}
	return last
}

// ownColour reports a colour the person chose without a theme (also the made-up themes of a single colour).
func ownColour(doc map[string]any) bool {
	set := func(v any) bool { s := fmt.Sprint(v); return v != nil && s != "0" && s != "false" && s != "" }
	browser, _ := doc["browser"].(map[string]any)
	theme, _ := browser["theme"].(map[string]any)
	for name, v := range theme {
		for _, p := range []string{"user_color", "color_variant", "is_grayscale"} {
			if strings.HasPrefix(name, p) && set(v) {
				return true
			}
		}
	}
	auto, _ := doc["autogenerated"].(map[string]any)
	t, _ := auto["theme"].(map[string]any)
	return set(t["color"])
}

// StoreItems lists the store items of a layer's settings (id -> StoreValue). They come from another computer: the
// kind, the id and the name are all checked here.
func StoreItems(m map[string]any) map[string]string {
	out := map[string]string{}
	for name, v := range m {
		id, ok := strings.CutPrefix(name, StorePref)
		raw, _ := v.(string)
		var value string
		if !ok || !ValidStoreID(id) || json.Unmarshal([]byte(raw), &value) != nil {
			continue
		}
		if kind, shown := SplitStoreValue(value); kind == StoreExtension || kind == StoreTheme || kind == StoreEdge {
			out[id] = StoreValue(kind, shown)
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
	for id, value := range items {
		if man.Prefs == nil {
			man.Prefs = map[string]any{}
		}
		man.Prefs[StorePref+id] = storeRaw(value)
	}
}

// StoreReadable says whether this system's store installs are read and set up.
func StoreReadable() bool { return storeRead }

func (s *Staged) stageStore(dir string, doc map[string]any) {
	if !storeRead {
		return
	}
	st := ReadStore(StoreDoc(dir, doc))
	s.Store = &st
	for id, value := range st.Installed {
		s.Prefs[policy.Common][StorePref+id] = storeRaw(value)
	}
}

// storeRaw is a value as the manifest holds settings: JSON text.
func storeRaw(value string) string {
	b, _ := json.Marshal(value)
	return string(b)
}
