package doctor

import (
	"context"
	"os"
	"sort"
	"strings"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/engine"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

func nameOf(m state.Mapping) string {
	n := m.LogicalName
	if n == "" {
		n = m.LogicalID
	}
	return textsafe.Clean(n)
}

func sameFamilyGroup(a, b string) bool {
	return discover.FamilyOf(a) != "" && discover.FamilyOf(a) == discover.FamilyOf(b)
}

// familyBrowsers lists the browser ids of the family a browser belongs to ("gecko" -> firefox, waterfox).
func familyBrowsers(family string) []string {
	if family == discover.FamilyChromium {
		return discover.ChromiumBrowsers
	}
	return []string{discover.Firefox, discover.Waterfox}
}

// checkProfiles: group C, the parts that exist today: the linked folders exist, and every synced profile is linked in
// every installed browser of the families in use.
func (r *run) checkProfiles(ctx context.Context, cfg *state.Config, maps []state.Mapping, s *session, o Options) {
	e := r.env
	if cfg == nil || cfg.Server == "" || cfg.DeviceID == "" {
		r.unchecked("profiles.linked", GProfiles, "", "this computer is not set up.")
		r.unchecked("profiles.folder_exists", GProfiles, "", "this computer is not set up.")
		r.unchecked("profiles.linked_everywhere", GProfiles, "", "this computer is not set up.")
		return
	}
	if len(cfg.Mappings) == 0 {
		r.warn("profiles.linked", GProfiles, "", "No browser profile on this computer is linked to a synced profile, so nothing is syncing here.", "Open the foxsync app and link a profile, or run: foxsync profiles")
	} else if len(maps) == 0 {
		r.warn("profiles.linked", GProfiles, "", "No linked profile matches \""+textsafe.Clean(o.Profile)+"\".", "Run: foxsync profiles")
	} else {
		r.pass("profiles.linked", GProfiles, "", itoaN(len(maps))+" browser profile(s) on this computer are linked to a synced profile.")
	}

	// each linked folder exists
	if len(maps) == 0 && len(cfg.Mappings) > 0 {
		r.unchecked("profiles.folder_exists", GProfiles, "", "no linked profile matches \""+textsafe.Clean(o.Profile)+"\".")
	}
	missing := 0
	for _, m := range maps {
		fi, err := os.Stat(m.Path)
		if err != nil || !fi.IsDir() {
			missing++
			r.fail("profiles.folder_exists", GProfiles, nameOf(m)+" ("+browserTitle(m.Family)+")", "The profile's folder is gone or cannot be opened, so it cannot sync.",
				"If you moved it, link the new folder: foxsync link <folder> --to "+m.LogicalID+"; otherwise unlink it: foxsync link <folder> --unlink")
		}
	}
	if missing == 0 && len(maps) > 0 {
		r.pass("profiles.folder_exists", GProfiles, "", "Every linked profile folder exists.")
	}

	r.checkUnknownFiles(maps)

	// every synced profile in every installed browser of the families in use
	installed := e.Installed()
	families := map[string]bool{} // gecko / chromium
	have := map[string]map[string]bool{}
	for _, m := range cfg.Mappings {
		if f := discover.FamilyOf(m.Family); f != "" {
			families[f] = true
		}
		if have[m.LogicalID] == nil {
			have[m.LogicalID] = map[string]bool{}
		}
		have[m.LogicalID][m.Family] = true
	}
	type want struct{ id, name, family string }
	var wants []want
	seen := map[string]bool{}
	for _, m := range cfg.Mappings {
		if !seen[m.LogicalID] && matches(m, o.Profile) {
			seen[m.LogicalID] = true
			wants = append(wants, want{m.LogicalID, nameOf(m), discover.FamilyOf(m.Family)})
		}
	}
	if s != nil && s.profErr == nil {
		for _, p := range s.profiles {
			if seen[p.ID] || (o.Profile != "" && p.ID != o.Profile && !equalFold(p.Name, o.Profile)) {
				continue
			}
			seen[p.ID] = true
			wants = append(wants, want{p.ID, textsafe.Clean(p.Name), familyOfServer(p)})
		}
	}
	sort.SliceStable(wants, func(i, j int) bool { return wants[i].name < wants[j].name })
	bad, looked := 0, 0
	for _, w := range wants {
		if !families[w.family] {
			continue // the computer does not use that family of browsers at all
		}
		looked++
		for _, b := range familyBrowsers(w.family) {
			if !installed[b] || have[w.id][b] {
				continue
			}
			bad++
			r.warn("profiles.linked_everywhere", GProfiles, w.name, browserTitle(b)+" is installed here, but this synced profile is not linked in it, so the profile does not appear in "+browserTitle(b)+".",
				"Run: foxsync variant create "+w.id+" --family "+b)
		}
	}
	if bad == 0 {
		if s == nil || s.profErr != nil || s.profiles == nil && s.me == nil {
			r.add(Result{ID: "profiles.linked_everywhere", Group: GProfiles, Status: Warn, Unchecked: true,
				Message: "Could not be checked against the server's list of profiles; only what is linked here was looked at, and nothing is missing there.", Fix: "Fix the server problem above, then run foxsync doctor again."})
			return
		}
		if looked == 0 {
			r.unchecked("profiles.linked_everywhere", GProfiles, "", "no synced profile of a browser family used here was found to compare.")
			return
		}
		r.pass("profiles.linked_everywhere", GProfiles, "", "Every synced profile is linked in every browser found installed that you use with foxsync.")
	}
}

// checkUnknownFiles names the files no rule of the policy covers (DESIGN section 72). Information only.
func (r *run) checkUnknownFiles(maps []state.Mapping) {
	pol := engine.TrustedPolicy(r.env.St)
	for _, m := range maps {
		if discover.FamilyOf(m.Family) == discover.FamilyChromium {
			continue
		}
		files := snapshot.Unnamed(m.Path, pol)
		if len(files) == 0 {
			continue
		}
		list := files
		if len(list) > 20 {
			list = list[:20]
		}
		msg := itoaN(len(files)) + " file(s) in this profile are unknown to foxsync and are not synced: " + textsafe.Clean(strings.Join(list, ", "))
		if len(files) > len(list) {
			msg += ", ..."
		}
		r.pass("profiles.unknown_files", GProfiles, nameOf(m)+" ("+browserTitle(m.Family)+")", msg)
	}
}

func familyOfServer(p api.Profile) string { return p.FamilyOf() }

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 32
		}
		if 'A' <= y && y <= 'Z' {
			y += 32
		}
		if x != y {
			return false
		}
	}
	return true
}
