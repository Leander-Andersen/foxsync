package engine

import (
	"context"
	"errors"
	"fmt"

	"foxsync/internal/discover"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// familyUnknown is returned when the server could not be asked: callers that must not guess treat it as a refusal.
const familyUnknown = "?"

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
		return familyUnknown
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
	if have == familyUnknown {
		return errors.New("could not check which browsers this synced profile belongs to (the server did not answer); nothing was changed, try again")
	}
	if have != "" && want != "" && have != want {
		return fmt.Errorf("this synced profile belongs to the %s browsers (%s); a %s profile cannot be synced with it. Browsers of different families do not share a profile", familyName(have), familyList(have), discover.BrowserTitle(browser))
	}
	return nil
}

// checkManifestFamily refuses a layer of the other browser family: a mapping of a Chromium browser takes only Chromium
// manifests and a Firefox or Waterfox mapping only Firefox-family ones, whatever the server serves (DESIGN section 53.1).
func checkManifestFamily(m state.Mapping, man *snapshot.Manifest, layer string) error {
	if man == nil {
		return nil
	}
	want := ""
	if isChromium(m) {
		want = snapshot.FamChromium
	}
	if man.Fam != want {
		return fmt.Errorf("layer %s of this synced profile belongs to the %s browsers, but %s is a %s profile: nothing was changed", layer, manifestFamilyName(man.Fam), m.Path, discover.BrowserTitle(m.Family))
	}
	return nil
}

func manifestFamilyName(fam string) string {
	if fam == snapshot.FamChromium {
		return "Chromium-family"
	}
	return "Firefox-family"
}

func familyName(f string) string {
	if f == discover.FamilyChromium {
		return "Chromium"
	}
	return "Firefox"
}

func familyList(f string) string {
	if f == discover.FamilyChromium {
		return "Chromium, Chrome, Brave, Vivaldi, Edge, Opera, Opera GX"
	}
	return "Firefox, Waterfox"
}
