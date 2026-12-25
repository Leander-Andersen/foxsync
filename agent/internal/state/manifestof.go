package state

import "strings"

// Which manifest a base stands for (DESIGN section 84). The server gives a base its id, so the id alone does not say that
// the manifest it hands out for it later is still the one this computer synced. The address of the manifest does: it is
// made from the content with the owner's key.

// NoteManifest remembers, while the program runs, which manifest a snapshot turned out to have; SetBase stores it.
func (s *State) NoteManifest(sid, blob string) {
	if sid != "" && blob != "" {
		s.manifests.Store(sid, blob)
	}
}

// ManifestOf is the manifest of a snapshot that is the base of a copy on this computer, "" when that is not known.
func (s *State) ManifestOf(sid string) (string, error) {
	m, err := s.loadKV("bases.json")
	for k, v := range m {
		if id, blob, ok := strings.Cut(v, " "); ok && id == sid && strings.HasPrefix(k, "manifest|") {
			return blob, err
		}
	}
	return "", err
}

func (s *State) setManifest(m kv, k, sid string) {
	k = "manifest|" + k
	if blob, ok := s.manifests.Load(sid); ok {
		m[k] = sid + " " + blob.(string)
	} else if id, _, _ := strings.Cut(m[k], " "); id != sid {
		delete(m, k)
	}
}
