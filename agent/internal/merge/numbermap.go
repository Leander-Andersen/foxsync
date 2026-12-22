package merge

// Container numbers belong to the computer, like an add-on's UUID (DESIGN section 68). NumberMap translates between a
// profile's own numbers and the synced ones. It holds only the numbers that differ and is one-to-one: a number that
// is in neither column means itself, and a number that is taken in the other column gets a fresh one.

// NumberMap is local number -> synced number.
type NumberMap struct {
	Map  map[int64]int64 `json:"map,omitempty"`
	Top  int64           `json:"top,omitempty"` // no number up to this one is given out as a fresh one
	high int64           // the highest number asked about
}

// Above makes sure fresh numbers are above n.
func (n *NumberMap) Above(x int64) {
	if !Reserved(x) && x > n.Top {
		n.Top = x
	}
}

// seen keeps fresh numbers above x without noting it in the record: Top only moves when a fresh one is given out.
func (n *NumberMap) seen(x int64) {
	if x > n.high {
		n.high = x
	}
}

func (n *NumberMap) fresh() int64 {
	n.Above(n.high)
	for l, s := range n.Map {
		n.Above(l)
		n.Above(s)
	}
	n.Top++
	return n.Top
}

func (n *NumberMap) set(local, synced int64) {
	if n.Map == nil {
		n.Map = map[int64]int64{}
	}
	n.Map[local] = synced
}

func (n *NumberMap) localOf(synced int64) (int64, bool) {
	for l, s := range n.Map {
		if s == synced {
			return l, true
		}
	}
	return 0, false
}

// Synced is the synced number of the profile's number local.
func (n *NumberMap) Synced(local int64) int64 {
	if Reserved(local) {
		return local
	}
	n.seen(local)
	if s, ok := n.Map[local]; ok {
		return s
	}
	if _, taken := n.localOf(local); !taken {
		return local
	}
	s := n.fresh() // made here under a number that stands for another synced one
	n.set(local, s)
	return s
}

// Local is the profile's number for the synced number synced. free says whether the profile can use it as it is: the
// number holds that container already, or was never used here.
func (n *NumberMap) Local(synced int64, free func(int64) bool) int64 {
	if Reserved(synced) {
		return synced
	}
	n.seen(synced)
	if l, ok := n.localOf(synced); ok {
		return l
	}
	if _, taken := n.Map[synced]; !taken && free(synced) {
		return synced
	}
	l := n.fresh()
	n.set(l, synced)
	return l
}

// Reserve keeps the synced number for a container the profile does not have: one made here under it gets another.
func (n *NumberMap) Reserve(synced int64, listed bool) {
	if _, mapped := n.Map[synced]; mapped || !listed {
		return
	}
	if _, taken := n.localOf(synced); !taken {
		n.seen(synced)
		n.set(synced, n.fresh())
	}
}

// Renumbered takes over a merge's renumbering (synced number -> synced number) of this computer's containers.
func (n *NumberMap) Renumbered(ren map[int64]int64) {
	moves, targets := map[int64]int64{}, map[int64]bool{}
	for from, to := range ren {
		n.Above(from)
		n.Above(to)
		l, ok := n.localOf(from)
		if !ok {
			if _, other := n.Map[from]; other {
				continue // no container of this profile has that synced number
			}
			l = from
		}
		moves[l], targets[to] = to, true
	}
	// an entry of a container that is gone can point where one is going: it steps aside
	for l, s := range n.Map {
		if _, moving := moves[l]; !moving && targets[s] {
			moves[l] = n.fresh()
		}
	}
	for l, s := range moves {
		if l == s {
			delete(n.Map, l)
		} else {
			n.set(l, s)
		}
	}
}
