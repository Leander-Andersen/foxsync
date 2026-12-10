package engine

import (
	"context"
	"fmt"

	"foxsync/internal/discover"
)

// ProfileFamily is the browser family ("gecko" or "chromium") of a synced profile: what the server says, else what the
// layers it already has say (an older server has no family), else what a local copy is. Unknown = "" (a new empty profile).
func (e *Engine) ProfileFamily(ctx context.Context, lid string) string {
	for _, m := range e.Cfg.Mappings {
		if m.LogicalID == lid {
			if f := discover.FamilyOf(m.Family); f != "" {
				return f
			}
		}
	}
	ps, err := e.API.ListProfiles(ctx)
	if err != nil {
		return ""
	}
	for _, p := range ps {
		if p.ID != lid {
			continue
		}
		for _, b := range discover.ChromiumBrowsers {
			if h := p.Heads[b]; h != nil && *h != "" {
				return discover.FamilyChromium
			}
		}
		if p.Family == discover.FamilyChromium {
			return p.Family
		}
		for _, b := range []string{discover.Firefox, discover.Waterfox} {
			if h := p.Heads[b]; h != nil && *h != "" {
				return discover.FamilyGecko
			}
		}
		if p.Family != "" {
			return p.Family
		}
	}
	return ""
}

// checkSameFamily refuses linking a profile of one browser family to a synced profile of the other: a Chromium profile
// cannot become a copy of a Firefox profile or the reverse (DESIGN section 53).
func (e *Engine) checkSameFamily(ctx context.Context, lid, browser string) error {
	have, want := e.ProfileFamily(ctx, lid), discover.FamilyOf(browser)
	if have != "" && want != "" && have != want {
		return fmt.Errorf("this synced profile belongs to the %s browsers (%s); a %s profile cannot be linked to it. Browsers of different families do not share a profile", familyName(have), familyList(have), discover.BrowserTitle(browser))
	}
	return nil
}

func familyName(f string) string {
	if f == discover.FamilyChromium {
		return "Chromium"
	}
	return "Firefox"
}

func familyList(f string) string {
	if f == discover.FamilyChromium {
		return "Chromium, Chrome, Brave, Vivaldi, Edge"
	}
	return "Firefox, Waterfox"
}
