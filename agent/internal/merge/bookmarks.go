package merge

import (
	"sort"

	"foxsync/internal/places"
)

func eqContent(a, b places.Node) bool {
	a.Index, b.Index = 0, 0
	return a == b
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
				// both changed: later lastModified wins (tie: local)
				if rn.Modified > ln.Modified {
					pick = "r"
					m.conflict("bookmark", g, "remote", ln)
				} else {
					pick = "l"
					m.conflict("bookmark", g, "local", rn)
				}
			case lok: // remote deleted it, local changed it
				if rtok && rt > ln.Modified && !root {
					m.conflict("bookmark", g, "remote", ln)
					continue
				}
				pick = "l"
				m.conflict("bookmark", g, "local", nil)
			default:
				if ltok && lt > rn.Modified && !root {
					m.conflict("bookmark", g, "local", rn)
					continue
				}
				pick = "r"
				m.conflict("bookmark", g, "remote", nil)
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
