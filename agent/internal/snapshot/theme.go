package snapshot

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"foxsync/internal/fsutil"
	"foxsync/internal/prefs"
)

// ThemePref names the active theme add-on. It is not synced as a pref: the theme travels as part of the profile's
// look (section 45) and is switched by ActivateTheme, because the pref alone does not change the theme.
const ThemePref = "extensions.activeThemeID"

// DefaultThemeID is the built-in default theme of Firefox and Waterfox.
const DefaultThemeID = "default-theme@mozilla.org"

// ActiveTheme returns the theme a closed profile uses (its extensions.activeThemeID; the default theme when unset).
func ActiveTheme(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "prefs.js"))
	if err != nil {
		return DefaultThemeID
	}
	m, _, _ := prefs.Parse(b)
	if s, ok := m[ThemePref].(string); ok && s != "" {
		return s
	}
	return DefaultThemeID
}

// HasTheme says whether the profile can use the theme without a download: it is listed in its extensions.json
// (built in or installed). A profile that never ran has no extensions.json: only the default theme is assumed.
func HasTheme(dir, id string) bool {
	if id == "" || id == DefaultThemeID {
		return true
	}
	for _, a := range readAddons(dir) {
		var aid, typ string
		_ = json.Unmarshal(a["id"], &aid)
		_ = json.Unmarshal(a["type"], &typ)
		if aid == id && typ == "theme" {
			return true
		}
	}
	return false
}

func readAddons(dir string) []map[string]json.RawMessage {
	b, err := os.ReadFile(filepath.Join(dir, "extensions.json"))
	if err != nil {
		return nil
	}
	var doc struct {
		Addons []map[string]json.RawMessage `json:"addons"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return nil
	}
	return doc.Addons
}

// ErrThemeMissing: the profile does not have that theme (a theme of the other browser, or one not installed here).
var ErrThemeMissing = errors.New("theme not available in this profile")

// ActivateTheme makes id the active theme of a CLOSED profile, the way the browser itself records it: every theme
// entry of extensions.json disabled except id, extensions.activeThemeID set, and the add-on startup cache
// (addonStartup.json.lz4, rebuilt by the browser) removed, since the browser starts the theme listed there and would
// otherwise keep the old one (verified with Firefox 161). A profile that never ran only gets the pref, which the
// browser honours when it installs its built-in themes on the first start.
func ActivateTheme(dir, id string) (changed bool, err error) {
	if id == "" || !ValidExtID(id) {
		return false, errors.New("invalid theme id")
	}
	ejPath := filepath.Join(dir, "extensions.json")
	raw, rerr := os.ReadFile(ejPath)
	if rerr == nil {
		doc := map[string]json.RawMessage{}
		var addons []map[string]json.RawMessage
		if json.Unmarshal(raw, &doc) != nil || json.Unmarshal(doc["addons"], &addons) != nil {
			return false, errors.New("extensions.json could not be read")
		}
		found := false
		for _, a := range addons {
			var aid, typ string
			_ = json.Unmarshal(a["id"], &aid)
			_ = json.Unmarshal(a["type"], &typ)
			if typ == "theme" && aid == id {
				found = true
			}
		}
		if !found && id != DefaultThemeID {
			return false, ErrThemeMissing
		}
		for _, a := range addons {
			var aid, typ string
			var active, disabled bool
			_ = json.Unmarshal(a["id"], &aid)
			_ = json.Unmarshal(a["type"], &typ)
			if typ != "theme" {
				continue
			}
			_ = json.Unmarshal(a["active"], &active)
			_ = json.Unmarshal(a["userDisabled"], &disabled)
			on := aid == id
			if active != on || disabled == on {
				a["active"], _ = json.Marshal(on)
				a["userDisabled"], _ = json.Marshal(!on)
				changed = true
			}
		}
		if changed {
			doc["addons"], _ = json.Marshal(addons)
			b, err := json.Marshal(doc)
			if err != nil {
				return false, err
			}
			mode := fs.FileMode(0o644)
			if fi, err := os.Stat(ejPath); err == nil {
				mode = fi.Mode().Perm()
			}
			if err := fsutil.WriteFileAtomic(ejPath, b, mode); err != nil {
				return false, err
			}
		}
	} else if !errors.Is(rerr, fs.ErrNotExist) {
		return false, rerr
	}
	// the pref
	pp := filepath.Join(dir, "prefs.js")
	m := prefs.Map{}
	mode := fs.FileMode(0o600)
	if b, err := fsutil.ReadIfThere(pp); err != nil {
		return changed, err
	} else if b != nil {
		m, _, _ = prefs.Parse(b)
		if fi, err := os.Stat(pp); err == nil {
			mode = fi.Mode().Perm()
		}
	}
	if cur, _ := m[ThemePref].(string); cur != id {
		m[ThemePref] = id
		if err := fsutil.WriteFileAtomic(pp, prefs.Serialise(m), mode); err != nil {
			return changed, err
		}
		changed = true
	}
	if changed {
		_ = os.Remove(filepath.Join(dir, "addonStartup.json.lz4"))
	}
	return changed, nil
}
