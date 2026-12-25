package merge

import (
	"sort"

	"foxsync/internal/places"
)

func eqContent(a, b places.Node) bool {
	a.Index, b.Index = 0, 0
	return a == b
}

// samePart: the same bookmark apart from its position and its time stamps. Two computers that make the same change
// at different moments agree on it, and a bookmark that was only touched is not an edit.
func samePart(a, b places.Node) bool {
	a.Index, b.Index = 0, 0
	a.Modified, b.Modified = 0, 0
	a.Added, b.Added = 0, 0
	return a == b
}

// mergeNode merges the parts of one bookmark both sides changed (parent, kind, title, address), three-way each. A part
// changed on both sides differently takes the value of the newer bookmark and is reported as real (true).
func mergeNode(bn places.Node, bok bool, ln, rn places.Node, lWins bool) (places.Node, []string) {
	var parts []string
	part := ""
	str := func(b, l, r string) string {
		switch {
		case l == r, l == b && bok:
			return r
		case r == b && bok:
			return l
		}
		parts = append(parts, part)
		if lWins {
			return l
		}
		return r
	}
	out := ln
	part = "parent"
	out.Parent = str(bn.Parent, ln.Parent, rn.Parent)
	part = "title"
	out.Title = str(bn.Title, ln.Title, rn.Title)
	part = "url"
	out.URL = str(bn.URL, ln.URL, rn.URL)
	if ln.Type != rn.Type {
		parts = append(parts, "type")
		if !lWins {
			out.Type = rn.Type
		}
	}
	out.Modified = max(ln.Modified, rn.Modified)
	if rn.Added != 0 && (ln.Added == 0 || rn.Added < ln.Added) {
		out.Added = rn.Added
	}
	out.Index = pickIndex(bn, bok, ln, rn)
	return out, parts
}

// bmTimes: the two change times of a bookmark (microseconds), clamped like every change time.
func (m *merger) bmTimes(ln, rn places.Node) (int64, int64) {
	l, r := ln.Modified, rn.Modified
	if lim := m.clampL(l/1_000_000) * 1_000_000; l > lim {
		l = lim
	}
	if lim := m.clampR(r/1_000_000) * 1_000_000; r > lim {
		r = lim
	}
	return l, r
}

// pickIndex chooses the position of a node both sides agree on in content: the side that moved
// it wins; if both moved it, the smaller index (order independent).
func pickIndex(bn places.Node, bok bool, l, r places.Node) int {
	switch {
	case l.Index == r.Index:
		return l.Index
	case bok && l.Index == bn.Index:
		return r.Index
	case bok && r.Index == bn.Index:
		return l.Index
	}
	return min(l.Index, r.Index)
}

const unfiled = "unfiled_____"

func (m *merger) bookmarks(b, l, r *places.Tree) *places.Tree {
	empty := &places.Tree{Nodes: map[string]places.Node{}}
	if b == nil {
		b = empty
	}
	if l == nil {
		l = empty
	}
	if r == nil {
		r = empty
	}
	if b == empty && l == empty && r == empty {
		return nil
	}
	nowUS := m.o.Now * 1_000_000 // Places times are microseconds
	out := &places.Tree{Nodes: map[string]places.Node{}, Tombstones: map[string]int64{}}
	guids := map[string]bool{}
	for _, t := range []*places.Tree{b, l, r} {
		for g := range t.Nodes {
			guids[g] = true
		}
	}
	sorted := make([]string, 0, len(guids))
	for g := range guids {
		sorted = append(sorted, g)
	}
	sort.Strings(sorted)
	for _, g := range sorted {
		bn, bok := b.Nodes[g]
		ln, lok := l.Nodes[g]
		rn, rok := r.Nodes[g]
		lt, ltok := l.Tombstones[g]
		rt, rtok := r.Tombstones[g]
		root := places.RootGUIDs[g]
		var pick string
		var merged *places.Node
		switch threeWay(bok, lok, rok, lok && rok && eqContent(ln, rn), lok && bok && eqContent(ln, bn), rok && bok && eqContent(rn, bn)) {
		case "none":
			continue
		case "l":
			pick = "l"
		case "r":
			pick = "r"
		case "c":
			switch {
			case lok && rok:
				// both changed the same bookmark: the parts (parent, kind, title, address) are merged one by one,
				// a part changed on both differently takes the newer bookmark's value
				lt, rt := m.bmTimes(ln, rn)
				lw := !m.lostBefore("bookmark", g, ln, lt/1_000_000) && (lt > rt || (lt == rt && newest(0, 0, ln, rn)))
				mn, parts := mergeNode(bn, bok, ln, rn, lw)
				merged = &mn
				if len(parts) > 0 {
					if lw {
						m.conflictParts("bookmark", g, "local", rn, lt/1_000_000, rt/1_000_000, parts)
					} else {
						m.conflictParts("bookmark", g, "remote", ln, rt/1_000_000, lt/1_000_000, parts)
					}
				}
				pick = "l"
			case lok: // remote deleted it, local changed it: the changed bookmark is kept
				if bok && samePart(ln, bn) {
					continue // only touched (time stamp, position): the deletion stands
				}
				if m.lostBefore("bookmark", g, ln, ln.Modified/1_000_000) {
					continue // the owner decided the deletion over this very bookmark: it stays deleted
				}
				pick = "l"
				m.conflictAt("bookmark", g, "local", nil, ln.Modified/1_000_000, rt/1_000_000)
			default:
				if bok && samePart(rn, bn) {
					continue
				}
				if m.lostBefore("bookmark", g, rn, rn.Modified/1_000_000) {
					continue
				}
				pick = "r"
				m.conflictAt("bookmark", g, "remote", nil, rn.Modified/1_000_000, lt/1_000_000)
			}
		}
		// a node only one side has, against a newer tombstone of the other side: deleted. A tombstone the base already
		// had is no news: the node was put back after that deletion (the edit won a conflict, "use this computer's copy",
		// a restore), however old its own date is.
		bt := b.Tombstones[g]
		if !bok && pick == "l" && !rok && rtok && rt > max(ln.Modified, bt) && !root {
			continue
		}
		if !bok && pick == "r" && !lok && ltok && lt > max(rn.Modified, bt) && !root {
			continue
		}
		n := ln
		if pick == "r" {
			n = rn
		}
		if merged != nil {
			n = *merged
		}
		if lok && rok && eqContent(ln, rn) {
			n.Index = pickIndex(bn, bok, ln, rn)
		}
		out.Nodes[g] = n
	}
	// tombstones: what either side recorded, plus deletions found now; never for live nodes
	for g := range guids {
		if _, live := out.Nodes[g]; live || places.RootGUIDs[g] {
			continue
		}
		var t int64
		if x, ok := l.Tombstones[g]; ok {
			t = max(t, x)
		}
		if x, ok := r.Tombstones[g]; ok {
			t = max(t, x)
		}
		if t == 0 {
			if _, inB := b.Nodes[g]; inB {
				t = nowUS
			}
		}
		if t > 0 {
			out.Tombstones[g] = t
		}
	}
	for g, t := range l.Tombstones {
		if _, live := out.Nodes[g]; !live {
			out.Tombstones[g] = max(out.Tombstones[g], t)
		}
	}
	for g, t := range r.Tombstones {
		if _, live := out.Nodes[g]; !live {
			out.Tombstones[g] = max(out.Tombstones[g], t)
		}
	}
	fixTree(out)
	if len(out.Tombstones) == 0 {
		out.Tombstones = nil
	}
	if len(out.Nodes) == 0 && out.Tombstones == nil {
		return nil
	}
	return out
}

// FixTree repairs a tree after single bookmarks were swapped in it, the way a merge does.
func FixTree(t *places.Tree) { fixTree(t) }

// fixTree repairs what independent per-guid merging can break: children of a deleted folder
// (moved to unfiled), parents that are not folders, cycles, and gaps/duplicates in positions.
func fixTree(t *places.Tree) {
	if _, ok := t.Nodes["root________"]; !ok {
		return
	}
	for g, n := range t.Nodes {
		if g == "root________" {
			continue
		}
		p, ok := t.Nodes[n.Parent]
		if !ok || p.Type != places.TypeFolder || n.Parent == g {
			n.Parent = unfiled
			if _, ok := t.Nodes[unfiled]; !ok {
				n.Parent = "root________"
			}
			t.Nodes[g] = n
		}
	}
	for g := range t.Nodes {
		seen := map[string]bool{}
		for cur := g; cur != "root________"; cur = t.Nodes[cur].Parent {
			if seen[cur] {
				n := t.Nodes[g]
				n.Parent = unfiled
				t.Nodes[g] = n
				break
			}
			seen[cur] = true
			if _, ok := t.Nodes[cur]; !ok {
				break
			}
		}
	}
	kids := map[string][]string{}
	for g, n := range t.Nodes {
		if g != "root________" {
			kids[n.Parent] = append(kids[n.Parent], g)
		}
	}
	for p, list := range kids {
		sort.Slice(list, func(i, j int) bool {
			a, b := t.Nodes[list[i]], t.Nodes[list[j]]
			if a.Index != b.Index {
				return a.Index < b.Index
			}
			return list[i] < list[j]
		})
		for i, g := range list {
			n := t.Nodes[g]
			n.Index = i
			t.Nodes[g] = n
		}
		_ = p
	}
}
