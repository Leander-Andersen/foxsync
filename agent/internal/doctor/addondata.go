package doctor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"foxsync/internal/discover"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

// checkAddonData notes add-on databases that do not fit their blob files (DESIGN section 70). Read only, and only with
// the browser closed. It is information: nothing here fails, and nothing is advised that could remove data.
func (r *run) checkAddonData(maps []state.Mapping) {
	const id = "profiles.addon_data"
	for _, m := range maps {
		if discover.FamilyOf(m.Family) == discover.FamilyChromium {
			continue
		}
		if in, _ := r.env.InUse(m.Path); in {
			continue
		}
		var stray, lost []string
		for _, p := range snapshot.InspectAddonData(m.Path) {
			name := addonName(m.Path, p.Origin)
			if len(p.Stray) > 0 {
				stray = append(stray, name)
			}
			if len(p.Missing) > 0 {
				lost = append(lost, name)
			}
		}
		subject := nameOf(m) + " (" + browserTitle(m.Family) + ")"
		if len(stray) > 0 {
			r.pass(id, GProfiles, subject, "Note: an add-on's data folder holds a file left over from an earlier version of foxsync ("+listNames(stray)+"). Saving may fail once in that add-on and then works; nothing needs to be done.")
		}
		if len(lost) > 0 {
			r.pass(id, GProfiles, subject, "Note: one saved value of an add-on is incomplete, left by an earlier version of foxsync ("+listNames(lost)+"). The add-on may show an old value, or none, until it saves that setting again. Do not remove the add-on: that removes its data.")
		}
	}
}

func listNames(n []string) string {
	slices.Sort(n)
	return strings.Join(slices.Compact(n), ", ")
}

// addonName is the add-on's display name for its storage folder, else "an add-on".
func addonName(profile, origin string) string {
	uuid, _, _ := strings.Cut(strings.TrimPrefix(origin, "moz-extension+++"), "^")
	var doc struct {
		Addons []struct {
			ID            string `json:"id"`
			DefaultLocale struct {
				Name string `json:"name"`
			} `json:"defaultLocale"`
		} `json:"addons"`
	}
	b, _ := os.ReadFile(filepath.Join(profile, "extensions.json"))
	_ = json.Unmarshal(b, &doc)
	for id, u := range snapshot.LocalUUIDs(profile) {
		if !strings.EqualFold(u, uuid) {
			continue
		}
		for _, a := range doc.Addons {
			if a.ID == id && a.DefaultLocale.Name != "" {
				return textsafe.Clean(a.DefaultLocale.Name)
			}
		}
	}
	return "an add-on"
}
