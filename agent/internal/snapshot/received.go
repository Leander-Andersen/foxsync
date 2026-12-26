package snapshot

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"foxsync/internal/places"
)

// A file an apply leaves alone was never received: the copy still stands on what it had before. These are the parts of
// a manifest such a thing can be, each under a key:
//
//	f:<path>            a file
//	x:<extension id>    an extension record
//	s:<id>\x00<key>     one storage file of an extension
//	prefs, bookmarks    the settings and the bookmark tree of the layer
const (
	keyPrefs     = "prefs"
	keyBookmarks = "bookmarks"
)

// NoEntry is the value of a key the manifest does not have.
var NoEntry = json.RawMessage("null")

func splitStorage(key string) (id, k string) {
	id, k, _ = strings.Cut(strings.TrimPrefix(key, "s:"), "\x00")
	return id, k
}

// Part returns what m holds under key, NoEntry when nothing (or m is nil).
func (m *Manifest) Part(key string) json.RawMessage {
	var v any
	switch {
	case m == nil:
	case key == keyPrefs:
		if len(m.Prefs) > 0 {
			v = m.Prefs
		}
	case key == keyBookmarks:
		if m.Bookmarks != nil {
			v = m.Bookmarks
		}
	case strings.HasPrefix(key, "f:"):
		if e, ok := m.Files[key[2:]]; ok {
			v = e
		}
	case strings.HasPrefix(key, "x:"):
		if r := m.Extensions[key[2:]]; r != nil {
			v = r
		}
	case strings.HasPrefix(key, "s:"):
		id, k := splitStorage(key)
		if r := m.Extensions[id]; r != nil {
			if e, ok := r.Storage[k]; ok {
				v = e
			}
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return NoEntry
	}
	return b
}

func decode[T any](raw json.RawMessage) (v T, ok bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return v, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return v, d.Decode(&v) == nil
}

// SamePart says whether two values of a key have the same content (times and permissions do not count).
func SamePart(key string, a, b json.RawMessage) bool {
	norm := func(raw json.RawMessage) string {
		var v any
		switch {
		case strings.HasPrefix(key, "f:"), strings.HasPrefix(key, "s:"):
			if e, ok := decode[FileEntry](raw); ok {
				e.MTime, e.Mode = 0, 0
				v = e
			}
		case strings.HasPrefix(key, "x:"):
			if r, ok := decode[ExtRecord](raw); ok {
				if r.XPI != nil {
					r.XPI.MTime, r.XPI.Mode = 0, 0
				}
				for k, e := range r.Storage {
					e.MTime, e.Mode = 0, 0
					r.Storage[k] = e
				}
				v = r
			}
		case key == keyBookmarks:
			if t, ok := decode[places.Tree](raw); ok {
				t.Tombstones = nil // they are not in a tree read from disk
				v = t
			}
		default:
			if x, ok := decode[any](raw); ok {
				v = x
			}
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	return norm(a) == norm(b)
}

// WithParts returns a copy of m that holds the given values (NoEntry: without the key). m is not changed.
func (m *Manifest) WithParts(parts map[string]json.RawMessage) *Manifest {
	out := *m
	out.Files = maps.Clone(m.Files)
	if out.Files == nil {
		out.Files = map[string]FileEntry{}
	}
	out.Extensions = map[string]*ExtRecord{}
	for id, r := range m.Extensions {
		c := *r
		c.Storage = maps.Clone(r.Storage)
		out.Extensions[id] = &c
	}
	keys := slices.Sorted(maps.Keys(parts))
	slices.Reverse(keys) // whole extensions ("x:") before their storage files ("s:")
	for _, key := range keys {
		raw := parts[key]
		switch {
		case key == keyPrefs:
			out.Prefs, _ = decode[map[string]any](raw)
		case key == keyBookmarks:
			out.Bookmarks = nil
			if t, ok := decode[places.Tree](raw); ok {
				out.Bookmarks = &t
			}
		case strings.HasPrefix(key, "f:"):
			delete(out.Files, key[2:])
			if e, ok := decode[FileEntry](raw); ok {
				out.Files[key[2:]] = e
			}
		case strings.HasPrefix(key, "x:"):
			delete(out.Extensions, key[2:])
			if r, ok := decode[ExtRecord](raw); ok {
				out.Extensions[key[2:]] = &r
			}
		case strings.HasPrefix(key, "s:"):
			id, k := splitStorage(key)
			r := out.Extensions[id]
			if r == nil {
				continue
			}
			delete(r.Storage, k)
			if e, ok := decode[FileEntry](raw); ok {
				if r.Storage == nil {
					r.Storage = map[string]FileEntry{}
				}
				r.Storage[k] = e
			}
		}
	}
	if len(out.Extensions) == 0 {
		out.Extensions = nil
	}
	return &out
}

// WithoutContent is m with nothing in it that a merge compares: what is left of a base when it is not known what the
// copy had. A merge on it keeps both sides and removes nothing.
func (m *Manifest) WithoutContent() *Manifest {
	out := *m
	out.Files, out.Extensions, out.Prefs, out.Bookmarks, out.Look = map[string]FileEntry{}, nil, nil, nil, nil
	return &out
}

// KeptKeys are the keys of a layer that the kept local files stand for: those the applied manifest, the one before it or
// an earlier record (had) knows.
func KeptKeys(kept []string, uuids map[string]string, old, applied *Manifest, had map[string]json.RawMessage) []string {
	byUUID := uuidToIDMap(uuids)
	seen := map[string]bool{}
	add := func(key string) {
		if _, ok := had[key]; ok || string(old.Part(key)) != "null" || string(applied.Part(key)) != "null" {
			seen[key] = true
		}
	}
	addExt := func(id string) {
		add("x:" + id)
		for key := range had { // storage files that were not received before stay so
			if strings.HasPrefix(key, "s:"+id+"\x00") {
				add(key)
			}
		}
	}
	for _, rel := range kept {
		switch {
		case rel == "prefs.js" || rel == "Preferences":
			add(keyPrefs)
		case rel == "Bookmarks":
			add(keyBookmarks)
		case rel == "extensions.json":
			for _, m := range []*Manifest{old, applied} {
				if m != nil {
					for id := range m.Extensions {
						addExt(id)
					}
				}
			}
			for key := range had {
				if id, ok := strings.CutPrefix(key, "x:"); ok {
					addExt(id)
				}
			}
		default:
			if id, ok := strings.CutPrefix(rel, "extensions/"); ok && strings.HasSuffix(id, ".xpi") {
				addExt(strings.TrimSuffix(id, ".xpi"))
			}
			if uuid, below, ok := splitExtStorageRel(rel); ok && byUUID[uuid] != "" {
				dir, _, _ := strings.Cut(strings.TrimPrefix(rel, "storage/default/"), "/")
				_, attrs, _ := strings.Cut(dir, "^")
				if attrs != "" {
					attrs = "^" + attrs
				}
				add("s:" + byUUID[uuid] + "\x00" + attrs + "|" + below)
			}
			add("f:" + rel)
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// StillOut says whether what a key stands for is still not staged, so nothing is known about it yet.
func (s *Staged) StillOut(key string) bool {
	out := func(rels ...string) bool {
		return slices.ContainsFunc(rels, s.linked) || slices.ContainsFunc(s.Deferred, func(d DeferredFile) bool { return slices.Contains(rels, d.Rel) })
	}
	ext := func(id string) bool {
		return s.keepExts || s.keepExt[id] || out("extensions.json", "extensions/"+id+".xpi")
	}
	switch {
	case key == keyPrefs:
		return s.keepPrefs || out("prefs.js", "Preferences")
	case key == keyBookmarks:
		return out("Bookmarks", "places.sqlite")
	case strings.HasPrefix(key, "f:"):
		return out(key[2:])
	case strings.HasPrefix(key, "x:"):
		return ext(key[2:])
	case strings.HasPrefix(key, "s:"):
		id, k := splitStorage(key)
		return ext(id) || inUnit(s.deferredExt[id], k) || s.linked(s.storagePath(id, k))
	}
	return false
}
