package hwid

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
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

// The ports of a card have addresses that follow each other, and a card with two ports that moves must not count as
// two shared parts: addresses of one maker no further apart than this are one card.
const portStep = 8

// What one part and all of them send at most: the server takes no more than maxValues (worker/src/hardware.ts).
const (
	maxPorts  = 4
	maxValues = 48
)

// cardNames gives each network address the name of its card.
func cardNames(readings []Reading) map[string]string {
	var all []uint64
	for _, r := range readings {
		if r.Unread != "" || r.LeftOut != "" {
			continue
		}
		if kind, value, why := normalise(r); kind == NIC && why == "" {
			n, _ := strconv.ParseUint(value, 16, 64)
			all = append(all, n)
		}
	}
	slices.Sort(all)
	names := map[string]string{}
	card, ports := "", map[string]int{}
	for i, n := range all {
		if i == 0 || n-all[i-1] > portStep || n>>24 != all[i-1]>>24 {
			card = "nic " + strconv.FormatUint(n, 16)
		}
		v := fmt.Sprintf("%012x", n)
		if i > 0 && n == all[i-1] {
			continue
		}
		// only the lowest ports are sent, the same ones on every system
		if ports[card]++; ports[card] <= maxPorts {
			names[v] = card
		}
	}
	return names
}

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
	cardsOf := cardNames(c.Readings)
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
			card := cardsOf[value]
			if card == "" {
				continue
			}
			class, names = 1, []string{card}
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
		if n == maxParts || len(out)+len(u.values) > maxValues {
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
