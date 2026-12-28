package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"foxsync/internal/snapshot"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
	"foxsync/internal/textsafe"
)

// What a round changes, and uploading what changes by itself less often (DESIGN section 80).

// StWaiting: the only differences are add-on data or files that keep changing by themselves; nothing was committed.
const StWaiting = "waiting"

// changes is the list of what differs between two manifests, by name only. self says that everything in it is add-on
// data or a plain file, which is what may wait.
func changes(was, is *snapshot.Manifest) (names []string, self bool) {
	if was == nil {
		was = &snapshot.Manifest{}
	}
	self = true
	add := func(name string, mayWait bool) {
		if n := textsafe.Clean(name); !slices.Contains(names, n) {
			names = append(names, n)
		}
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
			if isStorePref(k) {
				add("the list of extensions from the store", false)
			} else if snapshot.IsHistoryPref(k) {
				add("the history choice and marks of deleted visits", false)
			} else if snapshot.IsSitePref(k) {
				add("zoom and site permissions", false)
			} else {
				add(k, false)
			}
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

type backgroundKey struct{}
type atOnceKey struct{}

// Background marks a push of the background sync while the browser runs: the only kind in which something may wait.
func Background(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundKey{}, true)
}

func (e *Engine) clock() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

// selfWait is how long after their last upload items wait that were the only difference count times in a row.
func selfWait(count int) time.Duration {
	unit := testknob.Millis("FOXSYNC_TEST_SELF_WAIT_MS", 20*time.Minute)
	switch {
	case count < 3:
		return 0
	case count == 3:
		return unit
	case count == 4:
		return 2 * unit
	}
	return 3 * unit
}

// holdSelfChange says whether this round's upload of the layer waits, and records that it does.
func (e *Engine) holdSelfChange(ctx context.Context, m state.Mapping, layer string, names []string, self bool) bool {
	if ctx.Value(backgroundKey{}) == nil || ctx.Value(atOnceKey{}) != nil || !self {
		return false
	}
	all := e.St.SelfChanges(m.Key(), layer)
	i := setOf(all, names)
	if i < 0 {
		return false
	}
	now := e.clock().UnixMilli()
	until := all[i].SentAt + selfWait(all[i].Count).Milliseconds()
	if now >= until || now < all[i].SentAt { // due, or the clock was set back
		return false
	}
	all[i].Until = until
	// not remembered: upload now rather than wait without status being able to say so
	return e.St.SetSelfChanges(m.Key(), layer, all) == nil
}

// maxSets is how many sets of self-changing items a layer remembers.
const maxSets = 4

func setOf(all []state.SelfChange, names []string) int {
	return slices.IndexFunc(all, func(c state.SelfChange) bool { return slices.Equal(c.Items, names) })
}

// sentSelfChange records a committed round of the layer. A set of its own keeps its count whatever else is sent in
// between: another file the user edits now and then does not start it over.
func (e *Engine) sentSelfChange(m state.Mapping, layer string, names []string, self bool) {
	all := e.St.SelfChanges(m.Key(), layer)
	now := e.clock().UnixMilli()
	for i := range all {
		all[i].Until = 0
		if !slices.ContainsFunc(all[i].Items, func(n string) bool { return !slices.Contains(names, n) }) {
			all[i].SentAt = now // uploaded, alone or along with something else
		}
	}
	if self {
		c := state.SelfChange{Items: names, SentAt: now}
		if i := setOf(all, names); i >= 0 {
			c = all[i] // read before Delete, which empties the last place
			all = slices.Delete(all, i, i+1)
		}
		c.Count++
		all = append([]state.SelfChange{c}, all...)
		all = all[:min(len(all), maxSets)]
	}
	if len(all) > 0 {
		_ = e.St.SetSelfChanges(m.Key(), layer, all)
	}
}

// nothingWaits clears the waiting mark of a layer that has nothing to upload (any more).
func (e *Engine) nothingWaits(m state.Mapping, layer string) {
	all := e.St.SelfChanges(m.Key(), layer)
	if !slices.ContainsFunc(all, func(c state.SelfChange) bool { return c.Until != 0 }) {
		return
	}
	for i := range all {
		all[i].Until = 0
	}
	_ = e.St.SetSelfChanges(m.Key(), layer, all)
}

// waitingSet is the set of the layer that waits, nil when none does.
func (e *Engine) waitingSet(m state.Mapping, layer string) *state.SelfChange {
	for _, c := range e.St.SelfChanges(m.Key(), layer) {
		if c.Until != 0 {
			return &c
		}
	}
	return nil
}

// Holds says whether a change of the layer is being held back.
func (e *Engine) Holds(m state.Mapping, layer string) bool { return e.waitingSet(m, layer) != nil }

// WaitingNote says what of the layer waits and when it goes; "" when nothing does.
func (e *Engine) WaitingNote(m state.Mapping, layer string) string {
	c := e.waitingSet(m, layer)
	if c == nil {
		return ""
	}
	return fmt.Sprintf("a change of %s waits, because it keeps changing by itself: it is uploaded by the first background sync after %s, or at once with `foxsync sync` or when the browser closes",
		ChangeList(c.Items, 0), time.UnixMilli(c.Until).Format("15:04"))
}

// Waiting says whether a round left something for later.
func Waiting(res []LayerResult) bool {
	return slices.ContainsFunc(res, func(r LayerResult) bool { return r.Status == StWaiting })
}

// withOthers redoes a round in which one layer waits while another committed a change of another kind: that change
// takes everything that waits along.
func (e *Engine) withOthers(ctx context.Context, m state.Mapping, res []LayerResult, again func(context.Context) ([]LayerResult, error)) ([]LayerResult, error) {
	other := slices.ContainsFunc(res, func(r LayerResult) bool {
		return (r.Status == StPushed || r.Status == StMerged) && !r.self
	})
	if !Waiting(res) || !other {
		return res, nil
	}
	second, err := again(context.WithValue(ctx, atOnceKey{}, true))
	for i, r := range res {
		if r.Status != StWaiting {
			continue
		}
		for _, s := range second {
			if s.Layer == r.Layer {
				res[i] = s
			}
		}
	}
	return res, err
}
