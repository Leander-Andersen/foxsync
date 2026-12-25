package engine

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"foxsync/internal/snapshot"
	"foxsync/internal/textsafe"
)

// What a round changes, and uploading what changes by itself less often (DESIGN section 80).

// changes is the list of what differs between two manifests, by name only. self says that everything in it is add-on
// data or a plain file.
func changes(was, is *snapshot.Manifest) (names []string, self bool) {
	if was == nil {
		was = &snapshot.Manifest{}
	}
	self = true
	add := func(name string, mayWait bool) {
		names = append(names, textsafe.Clean(name))
		self = self && mayWait
	}
	same := func(a, b any) bool {
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return string(x) == string(y)
	}
	sameFile := func(a, b snapshot.FileEntry) bool { return a.Mode == b.Mode && slices.Equal(a.Chunks, b.Chunks) }
	if !same(was.Bookmarks, is.Bookmarks) {
		add("bookmarks", false)
	}
	for _, k := range union(was.Prefs, is.Prefs) {
		a, ok1 := was.Prefs[k]
		b, ok2 := is.Prefs[k]
		if ok1 != ok2 || !same(a, b) {
			add(k, false)
		}
	}
	for _, rel := range union(was.Files, is.Files) {
		a, ok1 := was.Files[rel]
		b, ok2 := is.Files[rel]
		if ok1 == ok2 && sameFile(a, b) {
			continue
		}
		// history, site permissions, containers and settings are what the user does, not noise
		switch rel {
		case "places.sqlite", "permissions.sqlite", "content-prefs.sqlite", "containers.json", "user.js":
			add(rel, false)
		default:
			add(rel, true)
		}
	}
	for _, id := range union(was.Extensions, is.Extensions) {
		a, b := was.Extensions[id], is.Extensions[id]
		if a == nil || b == nil {
			add("add-on "+id, false)
			continue
		}
		if !same(a.Entry, b.Entry) || (a.XPI == nil) != (b.XPI == nil) || a.XPI != nil && !sameFile(*a.XPI, *b.XPI) {
			add("add-on "+id, false)
		}
		if !maps.EqualFunc(a.Storage, b.Storage, sameFile) {
			add("data of "+id, true)
		}
	}
	if !same(was.Look, is.Look) {
		add("look", false)
	}
	if !same(was.Conflicts, is.Conflicts) || !same(was.Decided, is.Decided) {
		add("conflict list", false)
	}
	slices.Sort(names)
	return names, self && len(names) > 0
}

func union[V any](a, b map[string]V) []string {
	out := slices.Collect(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// ChangeList is names as one line: at most ten, at most limit bytes (0: any length), then "and N more".
func ChangeList(names []string, limit int) string {
	out := ""
	for i, n := range names {
		next := n
		if i > 0 {
			next = out + ", " + n
		}
		if i == 10 || limit > 0 && i > 0 && len(next) > limit-len(" and 0000 more") {
			return fmt.Sprintf("%s and %d more", out, len(names)-i)
		}
		out = next
	}
	return out
}
