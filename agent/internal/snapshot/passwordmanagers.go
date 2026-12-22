package snapshot

import (
	"sort"
	"strings"

	"foxsync/internal/policy"
)

// Password manager data (DESIGN section 61) never leaves or enters a profile of this agent. Manifests written by older
// agents carry it, and older agents still in use compare what they hold with what the next head lists: an entry that
// disappears is a deletion to them. So the entries are FROZEN: ParseManifest moves them out of sight (nothing here
// applies, compares, merges or shows them), and CarryFrozen puts the parent snapshot's entries, unchanged, into every
// manifest that is committed on it.

// frozen is the part of a manifest this agent only passes on.
type frozen struct {
	storage   map[string]map[string]FileEntry // extension id -> ExtRecord.Storage
	files     map[string]FileEntry            // browser-extension-data/<id>/...
	conflicts []ConflictEntry
	decided   []ConflictEntry
}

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

// splitFrozen moves the password manager entries of a parsed manifest into m.frozen.
func (m *Manifest) splitFrozen() {
	f := frozen{}
	for id, r := range m.Extensions {
		if policy.IsPasswordManager(id) && len(r.Storage) > 0 {
			if f.storage == nil {
				f.storage = map[string]map[string]FileEntry{}
			}
			f.storage[id] = r.Storage
			r.Storage = nil
		}
	}
	for p, e := range m.Files {
		if policy.PasswordManagerPath(p) {
			if f.files == nil {
				f.files = map[string]FileEntry{}
			}
			f.files[p] = e
			delete(m.Files, p)
		}
	}
	m.Conflicts, f.conflicts = splitEntries(m.Conflicts)
	m.Decided, f.decided = splitEntries(m.Decided)
	m.frozen = f
}

// splitEntries separates the conflict entries about password manager data from the rest.
func splitEntries(l []ConflictEntry) (rest, secret []ConflictEntry) {
	is := func(c ConflictEntry) bool {
		switch c.Kind {
		case "file", "history":
			return policy.PasswordManagerPath(c.Key)
		case "extension-file": // "<id>/<storage key>"; "<id>.xpi" is the add-on itself
			id, _, ok := strings.Cut(c.Key, "/")
			return ok && policy.IsPasswordManager(id)
		}
		return false
	}
	for _, c := range l {
		if is(c) {
			secret = append(secret, c)
		}
	}
	if len(secret) == 0 {
		return l, nil
	}
	for _, c := range l {
		if !is(c) {
			rest = append(rest, c)
		}
	}
	return rest, secret
}

// CarryFrozen returns the manifest to commit: m with the parent's password manager entries, exactly as the parent has
// them, and none of its own. m is not changed. A nil parent (a first snapshot) carries nothing.
//
// Removing the add-on removes its storage entries with the record, as before. The entries of the old storage folder
// (browser-extension-data) stay: removing an add-on never removed that folder, so older agents kept listing it.
func (m *Manifest) CarryFrozen(parent *Manifest) *Manifest {
	out := *m
	out.frozen = frozen{}
	if parent == nil {
		return &out
	}
	f := parent.frozen
	if len(f.storage) > 0 {
		exts := make(map[string]*ExtRecord, len(m.Extensions))
		for id, r := range m.Extensions {
			if st := f.storage[id]; st != nil {
				nr := *r
				nr.Storage = st
				r = &nr
			}
			exts[id] = r
		}
		if m.Extensions != nil {
			out.Extensions = exts
		}
	}
	if len(f.files) > 0 {
		files := make(map[string]FileEntry, len(m.Files)+len(f.files))
		for p, e := range m.Files {
			files[p] = e
		}
		for p, e := range f.files {
			files[p] = e
		}
		out.Files = files
	}
	out.Conflicts = append(append([]ConflictEntry(nil), m.Conflicts...), f.conflicts...)
	out.Decided = append(append([]ConflictEntry(nil), m.Decided...), f.decided...)
	return &out
}

// WithoutFrozen returns a copy of m without the password manager entries that need one of the missing chunks, and what
// was left out. An add-on loses its storage entries as a whole or not at all: an older agent leaves the storage of a
// record without any alone, but removes the files a partial list does not name.
func (m *Manifest) WithoutFrozen(missing map[string]bool) (*Manifest, []string) {
	lacks := func(f FileEntry) bool {
		for _, c := range f.Chunks {
			if missing[c] {
				return true
			}
		}
		return false
	}
	out := *m
	f := frozen{storage: map[string]map[string]FileEntry{}, files: map[string]FileEntry{}, decided: m.frozen.decided}
	var left []string
	for id, st := range m.frozen.storage {
		whole := true
		for _, e := range st {
			whole = whole && !lacks(e)
		}
		if whole {
			f.storage[id] = st
		} else {
			left = append(left, "the storage of "+id)
		}
	}
	for p, e := range m.frozen.files {
		if lacks(e) {
			left = append(left, p)
		} else {
			f.files[p] = e
		}
	}
	for _, c := range m.frozen.conflicts {
		if e, ok := c.OtherFile(); ok && lacks(e) {
			left = append(left, "the other version of "+c.Key)
		} else {
			f.conflicts = append(f.conflicts, c)
		}
	}
	out.frozen = f
	sort.Strings(left)
	return &out, left
}
