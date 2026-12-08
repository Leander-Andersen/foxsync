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
func mergeNode(bn places.Node, bok bool, ln, rn places.Node) (places.Node, bool) {
	lWins := ln.Modified > rn.Modified || (ln.Modified == rn.Modified && newest(0, 0, ln, rn))
	real := false
	str := func(b, l, r string) string {
		switch {
		case l == r, l == b && bok:
			return r
		case r == b && bok:
			return l
		}
		real = true
		if lWins {
			return l
		}
		return r
	}
	out := ln
	out.Parent = str(bn.Parent, ln.Parent, rn.Parent)
	out.Title = str(bn.Title, ln.Title, rn.Title)
	out.URL = str(bn.URL, ln.URL, rn.URL)
	if ln.Type != rn.Type {
		real = true
		if !lWins {
			out.Type = rn.Type
		}
	}
	out.Modified = max(ln.Modified, rn.Modified)
	if rn.Added != 0 && (ln.Added == 0 || rn.Added < ln.Added) {
		out.Added = rn.Added
	}
	out.Index = pickIndex(bn, bok, ln, rn)
	return out, real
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
				mn, real := mergeNode(bn, bok, ln, rn)
				merged = &mn
				if real {
					if ln.Modified > rn.Modified || (ln.Modified == rn.Modified && newest(0, 0, ln, rn)) {
						m.conflictAt("bookmark", g, "local", rn, ln.Modified/1_000_000, rn.Modified/1_000_000)
					} else {
						m.conflictAt("bookmark", g, "remote", ln, rn.Modified/1_000_000, ln.Modified/1_000_000)
					}
				}
				pick = "l"
			case lok: // remote deleted it, local changed it: the changed bookmark is kept
				if bok && samePart(ln, bn) {
					continue // only touched (time stamp, position): the deletion stands
				}
				pick = "l"
				m.conflictAt("bookmark", g, "local", nil, ln.Modified/1_000_000, rt/1_000_000)
			default:
				if bok && samePart(rn, bn) {
					continue
				}
				pick = "r"
				m.conflictAt("bookmark", g, "remote", nil, rn.Modified/1_000_000, lt/1_000_000)
			}
		}
		// a node only one side has, against a newer tombstone of the other side: deleted
		if bok == false && pick == "l" && !rok && rtok && rt > ln.Modified && !root {
			continue
		}
		if bok == false && pick == "r" && !lok && ltok && lt > rn.Modified && !root {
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
