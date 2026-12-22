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

// checkAddonData: every add-on database fits its blob files (DESIGN section 70). Read only.
func (r *run) checkAddonData(maps []state.Mapping) {
	for _, m := range maps {
		if discover.FamilyOf(m.Family) == discover.FamilyChromium {
			continue
		}
		subject := nameOf(m) + " (" + browserTitle(m.Family) + ")"
		var stray, lost []string
		for _, p := range snapshot.InspectAddonData(m.Path) {
			name := addonName(m.Path, p.Origin)
			if len(p.Stray) > len(p.Pending) {
				stray = append(stray, name)
			}
			if len(p.Missing) > 0 {
				lost = append(lost, name)
			}
		}
		if len(stray) > 0 {
			r.fail("profiles.addon_data", GProfiles, subject, "An add-on may be unable to save: its data folder holds files that do not belong to its database ("+listNames(stray)+").",
				"Close "+browserTitle(m.Family)+", then run: foxsync sync (the files are moved aside, not deleted).")
		}
		if len(lost) > 0 {
			r.fail("profiles.addon_data", GProfiles, subject, "An add-on has lost part of its saved data: its database lists a file that is not there ("+listNames(lost)+"). That add-on's data is not uploaded from this computer until this is solved.",
				"Close "+browserTitle(m.Family)+" and run: foxsync sync (it puts the file back when a backup is certain to hold it). Otherwise change the setting in the add-on again, or remove and add the add-on.")
		}
		if len(stray)+len(lost) == 0 {
			r.pass("profiles.addon_data", GProfiles, subject, "Add-on databases match their files.")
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
