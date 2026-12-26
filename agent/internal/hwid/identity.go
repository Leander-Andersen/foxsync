package hwid

import (
	"sort"
	"strings"
)

// Sent is one value as it goes to the server: which part of the computer it belongs to, what it is and its hash.
// Values of one physical piece (a disk's serial and identifier, the system UUID and the board serial) share Part, so
// that the server counts the piece once (design section 99).
type Sent struct {
	Kind Kind   `json:"kind"`
	Part int    `json:"part"`
	Hash string `json:"hash"`
}

// maxParts is the server's limit.
const maxParts = 12

// samePort is how many characters of two network addresses must be equal for them to be ports of one card: the ports
// of a card have consecutive addresses, and a card with two ports that moves must not count as two shared parts.
const samePort = 10

type unit struct {
	class  int // 0 mainboard, 1 network card, 2 disk
	values []Sent
}

// Identity is what this computer says about itself: virtual, or its usable values grouped into parts.
func Identity(salt string, c Computer) (virtual bool, out []Sent) {
	if c.Virtual != "" {
		return true, nil
	}
	var units []*unit
	byName := map[string]*unit{}
	for _, r := range c.Readings {
		if r.Unread != "" || r.LeftOut != "" {
			continue
		}
		kind, value, why := normalise(r)
		if why != "" {
			continue
		}
		var class int
		var names []string // what makes two values one piece
		switch kind {
		case NIC:
			class, names = 1, []string{"nic " + value[:samePort]}
		case Disk, DiskID:
			// Windows asks the controller of an NVMe disk too, as "drive 0 (model) controller"
			class, names = 2, []string{"disk " + strings.TrimSuffix(r.Where, " controller"), string(kind) + " " + value}
		default:
			class, names = 0, []string{"board"}
		}
		var u *unit
		for _, n := range names {
			if found := byName[n]; found != nil && found != u {
				if u == nil {
					u = found
					continue
				}
				// two pieces turn out to be one
				u.values, found.values = append(u.values, found.values...), nil
				for k, v := range byName {
					if v == found {
						byName[k] = u
					}
				}
			}
		}
		if u == nil {
			u = &unit{class: class}
			units = append(units, u)
		}
		for _, n := range names {
			byName[n] = u
		}
		v := Sent{Kind: kind, Hash: Hash(salt, kind, value)}
		dup := false
		for _, have := range u.values {
			dup = dup || have == v
		}
		if !dup {
			u.values = append(u.values, v)
		}
	}
	// the same order on every run and both systems: the mainboard, then cards and disks by hash
	kept := units[:0]
	for _, u := range units {
		if len(u.values) > 0 {
			sort.Slice(u.values, func(i, j int) bool { return u.values[i].Hash < u.values[j].Hash })
			kept = append(kept, u)
		}
	}
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].class != kept[j].class {
			return kept[i].class < kept[j].class
		}
		return kept[i].values[0].Hash < kept[j].values[0].Hash
	})
	// too many: at most six cards, so that a server full of them still sends disks
	cards, n := 0, 0
	for _, u := range kept {
		if u.class == 1 {
			cards++
			if cards > maxParts/2 {
				continue
			}
		}
		if n == maxParts {
			break
		}
		for _, v := range u.values {
			v.Part = n
			out = append(out, v)
		}
		n++
	}
	return false, out
}
