package snapshot

import (
	"testing"

	"foxsync/internal/policy"
	"foxsync/internal/prefs"
)

func man(prefs map[string]any) *Manifest { return &Manifest{V: 4, Fam: FamChromium, Prefs: prefs} }

const (
	side    = "vertical_tabs.enabled"            // the shared name
	sideB   = "brave.tabs.vertical_tabs_enabled" // Brave's
	ownName = "opera.vertical_tabs.new_tab_on_top"
)

func TestShareOut(t *testing.T) {
	for _, c := range []struct {
		name                    string
		local, base, nativeBase any
		want                    any
		aligned                 bool
	}{
		{"first time: what is here is shared", "true", nil, nil, "true", false},
		{"changed here", "false", "true", "true", "false", false},
		{"not yet through the map, only the others have it: it stays", "true", "false", "true", "false", false},
		{"changed back here after an apply the own layer has not seen", "true", "false", "true", "true", true},
		{"not in the profile: the shared value is carried", nil, "true", nil, "true", true},
		{"unchanged and equal", "true", "true", "true", "true", true},
	} {
		s := &Staged{Prefs: stagedPrefs()}
		if c.local != nil {
			s.Prefs[policy.Native][sideB] = c.local
		}
		base, native, out := man(map[string]any{}), man(map[string]any{}), man(nil)
		if c.base != nil {
			base.Prefs[side] = c.base
		}
		if c.nativeBase != nil {
			native.Prefs[sideB] = c.nativeBase
		}
		s.ShareOut("brave", policy.Common, out, base, native, c.aligned)
		if out.Prefs[side] != c.want {
			t.Errorf("%s: %v, want %v", c.name, out.Prefs[side], c.want)
		}
	}
}

func TestShareOutCarriesWhatTheBrowserLacks(t *testing.T) {
	s := &Staged{Prefs: stagedPrefs()}
	out := man(nil)
	s.ShareOut("edge", policy.Mapped, out, man(map[string]any{ownName: "true"}), nil, true)
	if out.Prefs[ownName] != "true" {
		t.Fatalf("a browser without the setting removed it: %v", out.Prefs)
	}
}

func TestShareIn(t *testing.T) {
	in := func(shared, sharedBase, local, localBase string) any {
		out := ShareIn("brave",
			map[string]*Manifest{policy.Common: man(map[string]any{side: shared}), policy.Native: man(map[string]any{sideB: local})},
			map[string]*Manifest{policy.Common: man(map[string]any{side: sharedBase}), policy.Native: man(map[string]any{sideB: localBase})})
		return out[policy.Native].Prefs[sideB]
	}
	if got := in("false", "true", "true", "true"); got != "false" {
		t.Error("the shared value changed and did not arrive:", got)
	}
	if got := in("true", "true", "false", "true"); got != "false" {
		t.Error("only the own layer changed and was overwritten:", got)
	}
	if got := in("false", "true", "true", "false"); got != "false" {
		t.Error("both changed, the shared one speaks:", got)
	}
	if got := in("true", "true", "false", "false"); got != "true" {
		t.Error("an old difference: the shared one speaks:", got)
	}
	// a browser never gets the name of a setting it does not have
	mapped := man(map[string]any{ownName: "true"})
	out := ShareIn("edge", map[string]*Manifest{policy.Mapped: mapped, policy.Native: man(map[string]any{})}, nil)
	if len(out[policy.Mapped].Prefs) != 0 || out[policy.Native].Prefs[ownName] != nil || mapped.Prefs[ownName] != "true" {
		t.Error("foreign name handed to Edge, or the input was changed", out[policy.Mapped].Prefs, mapped.Prefs)
	}
}

func stagedPrefs() map[string]prefs.Map {
	return map[string]prefs.Map{policy.Common: {}, policy.Native: {}}
}
