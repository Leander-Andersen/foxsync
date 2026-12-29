package snapshot

import (
	"maps"

	"foxsync/internal/policy"
)

// A shared setting (DESIGN section 119) has two places: under its shared name in the common or the mapped layer, and
// under the browser's own name in its native layer, which is what an agent without the map syncs. The two functions
// here keep them one: whichever changed since the last sync speaks, and the shared one when both or neither did.

type alias struct{ target, shared, local string }

// aliases lists the pairs of one browser: its translations, and every name of the given maps that it shares.
func aliases(browser string, target string, names ...map[string]any) []alias {
	var out []alias
	if target == policy.Common {
		for _, t := range policy.Translations(browser) {
			out = append(out, alias{target, t.Shared, t.Local[browser]})
		}
		return out
	}
	seen := map[string]bool{}
	for _, m := range names {
		for name := range m {
			if !seen[name] && policy.MappedHere(browser, name) {
				seen[name] = true
				out = append(out, alias{target, name, name})
			}
		}
	}
	return out
}

// ShareOut completes a layer that is about to be sent: man is the common or the mapped layer as staged, base what it
// was at the last sync, nativeBase the same for the browser's own layer. Names of the mapped layer that this browser
// does not have are carried over: a browser never removes what it cannot speak about.
//
// aligned: this profile has synced with the map before, so it holds what was agreed, and whatever differs from that was
// changed here. Before that, a value that the own layer already had is not a change.
func (s *Staged) ShareOut(browser, target string, man, base, nativeBase *Manifest, aligned bool) {
	if man.Fam != FamChromium {
		return
	}
	own := map[string]any{}
	for name, v := range s.Prefs[policy.Native] {
		own[name] = v
	}
	var had map[string]any
	if base != nil {
		had = base.Prefs
	}
	for _, a := range aliases(browser, target, own, had) {
		local, here := s.Prefs[policy.Native][a.local]
		before, known := had[a.shared]
		if !aligned && here && known && before != local && nativeBase != nil && nativeBase.Prefs[a.local] == local {
			here = false // not changed here: what the others agreed on stays
		}
		if man.Prefs == nil {
			man.Prefs = map[string]any{}
		}
		if here {
			man.Prefs[a.shared] = local
		} else if known {
			man.Prefs[a.shared] = before
		}
	}
	if target == policy.Mapped {
		for name, v := range had {
			if !policy.MappedHere(browser, name) {
				if man.Prefs == nil {
					man.Prefs = map[string]any{}
				}
				man.Prefs[name] = v
			}
		}
	}
}

// ShareIn prepares the layers of an apply: a shared value that speaks is put under this browser's own name, and the
// mapped layer is cut to what this browser has. bases are the layers as last synced. The maps given are not changed.
func ShareIn(browser string, layers, bases map[string]*Manifest) map[string]*Manifest {
	out := maps.Clone(layers)
	pref := func(m map[string]*Manifest, target, name string) any {
		if x := m[target]; x != nil {
			return x.Prefs[name]
		}
		return nil
	}
	var native *Manifest
	if n := layers[policy.Native]; n != nil {
		c := *n
		c.Prefs = maps.Clone(n.Prefs)
		native = &c
		out[policy.Native] = native
	}
	var mapped *Manifest
	if m := layers[policy.Mapped]; m != nil {
		c := *m
		c.Prefs = map[string]any{}
		mapped = &c
		out[policy.Mapped] = mapped
	}
	for _, target := range []string{policy.Common, policy.Mapped} {
		m := layers[target]
		if m == nil {
			continue
		}
		for _, a := range aliases(browser, target, m.Prefs) {
			v, ok := m.Prefs[a.shared]
			if !ok {
				continue
			}
			if native != nil && v == pref(bases, target, a.shared) && pref(layers, policy.Native, a.local) != pref(bases, policy.Native, a.local) {
				continue // only the browser's own layer changed: it speaks
			}
			switch {
			case native != nil:
				if native.Prefs == nil {
					native.Prefs = map[string]any{}
				}
				native.Prefs[a.local] = v
			case target == policy.Mapped:
				mapped.Prefs[a.shared] = v
			default: // a translation without the own layer in this apply
				if mapped == nil {
					mapped = &Manifest{V: m.V, Fam: m.Fam, Prefs: map[string]any{}}
					out[policy.Mapped] = mapped
				}
				mapped.Prefs[a.local] = v
			}
		}
	}
	return out
}
