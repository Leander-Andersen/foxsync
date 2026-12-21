package snapshot

import (
	"strings"

	"foxsync/internal/policy"
)

// Password manager data (DESIGN section 61) never leaves or enters a profile. These are the places a manifest or a
// profile can carry it; the database shared by all add-ons is in extsyncdb.go.

// extOriginUUID says whether rel is an extension's origin folder (storage/default/moz-extension+++<uuid>[^attrs]) and
// returns its UUID in lower case.
func extOriginUUID(rel string) (string, bool) {
	l := strings.ToLower(rel)
	rest, ok := strings.CutPrefix(l, extStoragePrefix)
	if !ok || strings.Contains(rest, "/") {
		return "", false
	}
	uuid, _, _ := strings.Cut(rest, "^")
	return uuid, true
}

// passwordManagerUUIDs are the storage UUIDs (lower case) that prefs.js gives to password managers. Never nil.
func passwordManagerUUIDs(profileDir string) map[string]bool {
	out := map[string]bool{}
	for id, u := range LocalUUIDs(profileDir) {
		if policy.IsPasswordManager(id) && u != "" {
			out[strings.ToLower(u)] = true
		}
	}
	return out
}

// inPasswordManagerStorage says whether rel is a file in a password manager's origin folder of this profile.
func inPasswordManagerStorage(profileDir, rel string) bool {
	uuid, _, ok := splitExtStorageRel(rel)
	return ok && passwordManagerUUIDs(profileDir)[uuid]
}

// dropPasswordManagerData removes what older agents put into a manifest: the add-on's storage files, its legacy storage
// folder and the conflict entries about them. ParseManifest calls it, so comparing, merging, restoring, making a version
// current and the conflict list all see a manifest without it, and whatever this agent commits no longer references it.
// The record keeps its entry and XPI (the add-on still syncs) and has NO storage files, which makes every agent, old
// ones included, leave the local storage folder alone when it applies the record.
func (m *Manifest) dropPasswordManagerData() {
	for id, r := range m.Extensions {
		if policy.IsPasswordManager(id) {
			r.Storage = nil
		}
	}
	for p := range m.Files {
		if policy.PasswordManagerPath(p) {
			delete(m.Files, p)
		}
	}
	m.Conflicts = dropPasswordManagerEntries(m.Conflicts)
	m.Decided = dropPasswordManagerEntries(m.Decided)
}

func dropPasswordManagerEntries(l []ConflictEntry) []ConflictEntry {
	secret := func(c ConflictEntry) bool {
		switch c.Kind {
		case "file", "history":
			return policy.PasswordManagerPath(c.Key)
		case "extension-file": // "<id>/<storage key>"; "<id>.xpi" is the add-on itself
			id, _, ok := strings.Cut(c.Key, "/")
			return ok && policy.IsPasswordManager(id)
		}
		return false
	}
	out := l[:0:0]
	for _, c := range l {
		if !secret(c) {
			out = append(out, c)
		}
	}
	if len(out) == len(l) {
		return l
	}
	return out
}
