package merge

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
)

// IDField is the field of a containers.json entry, in snapshots, that names the container for good.
const IDField = "foxsyncId"

// nameField is the name the container had when the id was written. An older version carries both fields along, so a
// name that differs was changed by one.
const nameField = "foxsyncName"

// weakPrefix marks an id made up for a container an older version made: every computer makes the same one.
const weakPrefix = "old-"

func weakID(n int64, name string) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(n, 10) + "\x00" + name))
	return weakPrefix + hex.EncodeToString(sum[:12])
}

// NewContainerID is the id of a container made on this computer.
func NewContainerID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// DefaultID is the id of the container with number n when it is one of Firefox's own (1-4) and unedited (it has no
// name: an edit gives it one), the same on every computer; "" otherwise. An edited one is a container like any other.
func (d *ContainerDoc) DefaultID(n int64) string {
	if noName, _ := d.bare(n); n < 1 || n > lastDefault || d.ids[n] == nil || !noName {
		return ""
	}
	return "default-" + strconv.FormatInt(n, 10)
}

// Weak says whether id was made up from what an older version wrote.
func Weak(id string) bool { return strings.HasPrefix(id, weakPrefix) }

// ID is the id of the container with number n, "" when it has none.
func (d *ContainerDoc) ID(n int64) string {
	var h struct {
		ID string `json:"foxsyncId"`
	}
	_ = json.Unmarshal(d.ids[n], &h)
	return h.ID
}

// SetID gives the container with number n the id, noting its name with it; "" removes both fields.
func (d *ContainerDoc) SetID(n int64, id string) {
	o, err := parseObj(d.ids[n])
	if err != nil || d.ids[n] == nil {
		return
	}
	delete(o, IDField)
	delete(o, nameField)
	if id != "" {
		o[IDField], _ = json.Marshal(id)
		o[nameField], _ = json.Marshal(d.name(n))
	}
	d.ids[n], _ = json.Marshal(o)
}

// named is the name noted with the id.
func (d *ContainerDoc) named(n int64) string {
	var h struct {
		Name string `json:"foxsyncName"`
	}
	_ = json.Unmarshal(d.ids[n], &h)
	return h.Name
}

// Adopt: an older version can drop the ids. A container it left without one, under the number and name o has it, is
// still that one: the id somebody gave it wins over the made-up one.
func (d *ContainerDoc) Adopt(o *ContainerDoc) {
	for _, n := range d.Numbers() {
		id := o.ID(n)
		if _, used := d.Find(id); !used && Weak(d.ID(n)) && id != "" && !Weak(id) && d.SameName(n, o, n) {
			d.SetID(n, id)
		}
	}
}

// Settle does Adopt across the three versions of a merge: a made-up id that stands for the same container as a given
// one in any pair of them is replaced in all.
func Settle(docs ...*ContainerDoc) {
	ids := map[string]string{}
	for _, d := range docs {
		for _, o := range docs {
			for _, n := range d.Numbers() {
				if was, id := d.ID(n), o.ID(n); Weak(was) && id != "" && !Weak(id) && d.SameName(n, o, n) && (ids[was] == "" || id < ids[was]) {
					ids[was] = id
				}
			}
		}
	}
	for _, d := range docs {
		for _, n := range d.Numbers() {
			if id := ids[d.ID(n)]; id != "" {
				if _, used := d.Find(id); !used {
					d.SetID(n, id)
				}
			}
		}
	}
}

// Stamp notes every container's name with its id again; on false the notes are taken out, so that a merge compares
// only what the browser has.
func (d *ContainerDoc) Stamp(on bool) {
	for _, n := range d.Numbers() {
		id := d.ID(n)
		if id == "" {
			continue
		}
		if on {
			d.SetID(n, id)
			continue
		}
		o, _ := parseObj(d.ids[n])
		delete(o, nameField)
		d.ids[n], _ = json.Marshal(o)
	}
}

// Find is the number of the container with this id.
func (d *ContainerDoc) Find(id string) (int64, bool) {
	for _, n := range d.Numbers() {
		if id != "" && d.ID(n) == id {
			return n, true
		}
	}
	return 0, false
}

// SameName says whether container n and container other of o are called the same (name, or Firefox's own l10n id).
func (d *ContainerDoc) SameName(n int64, o *ContainerDoc, other int64) bool {
	return d.name(n) != "" && d.name(n) == o.name(other)
}

// Identify gives every container an id. base is the version d follows, already identified (nil: none). An older version
// writes new containers without ids: one that base has under the same number and name is that one.
//
// An older version also merges by number, so that a container it made can end up with the id (and data) of another one
// made elsewhere. With heal, a name it changed is therefore a second container, under a number above all of the version's
// (the same on every computer): the first one keeps its number and gets its name back. One container too many, never a wrong name over data.
func (d *ContainerDoc) Identify(base *ContainerDoc, heal bool) {
	top := d.Ceiling()
	if base != nil {
		top = max(top, base.Ceiling())
	}
	top = max(top, lastDefault+1)
	fresh := func() int64 { top++; return top }
	used := map[string]bool{}
	for _, n := range d.Numbers() {
		used[d.ID(n)] = true
	}
	for _, n := range d.Numbers() {
		id, noted, name := d.ID(n), d.named(n), d.name(n)
		switch {
		case heal && id != "" && !Reserved(n) && d.Renamed(n):
			d.split(n, id, noted, fresh)
		case id == "":
			covered := ""
			if id = d.DefaultID(n); id == "" && base != nil && base.Has(n) {
				if was := base.ID(n); n <= lastDefault || d.SameName(n, base, n) { // 1-4 are never given out again
					id = was
				} else if !used[was] {
					covered = was
				}
			}
			if id == "" || used[id] && id != d.DefaultID(n) {
				id = weakID(n, name)
			}
			used[id] = true
			d.SetID(n, id)
			if covered != "" && heal {
				to := fresh()
				e, _ := parseObj(base.ids[n])
				e["userContextId"] = json.RawMessage(strconv.FormatInt(to, 10))
				b, _ := json.Marshal(e)
				d.Add(b)
				used[covered] = true
			}
		}
	}
}

// split undoes a name change an older version made to the container at n: it gets its name back, and the new name
// becomes a container of its own.
func (d *ContainerDoc) split(n int64, id, old string, fresh func() int64) {
	o, err := parseObj(d.ids[n])
	if err != nil {
		return
	}
	newName := d.name(n)
	to := fresh()
	o["userContextId"] = json.RawMessage(strconv.FormatInt(to, 10))
	b, _ := json.Marshal(o)
	d.Add(b)
	d.SetID(to, weakID(n, newName))
	o["userContextId"] = json.RawMessage(strconv.FormatInt(n, 10))
	delete(o, "name")
	delete(o, "l10nId")
	delete(o, "l10nID")
	if l10n, own := strings.CutPrefix(old, "l:"); own {
		o["l10nId"], _ = json.Marshal(l10n)
	} else {
		o["name"], _ = json.Marshal(strings.TrimPrefix(old, "n:"))
	}
	d.ids[n], _ = json.Marshal(o)
	d.SetID(n, id)
	d.Label()
}

// Renamed says whether the name differs from the one noted with the id in a way that can mean two containers: an older
// version merges by number. 1-4 are never given out again, so a new name on an unedited one of those is a real rename.
func (d *ContainerDoc) Renamed(n int64) bool {
	noted := d.named(n)
	return noted != "" && noted != d.name(n) && (n > lastDefault || strings.HasPrefix(noted, "n:"))
}

// follow gives the containers of an older version the number they have now, so that only real changes count. One that
// is gone on both sides and whose number something else has is left out.
func (d *ContainerDoc) follow(local, remote *ContainerDoc) {
	out := map[int64]json.RawMessage{}
	var order []int64
	for _, n := range d.order {
		id, to, found := d.ID(n), n, false
		for _, side := range []*ContainerDoc{remote, local} {
			if at, ok := side.Find(id); ok && !found {
				to, found = at, true
			}
		}
		if !found && (local.Has(n) || remote.Has(n)) && !Reserved(n) {
			continue
		}
		e := d.ids[n]
		if to != n {
			o, _ := parseObj(e)
			o["userContextId"] = json.RawMessage(strconv.FormatInt(to, 10))
			e, _ = json.Marshal(o)
		}
		out[to] = e
		order = append(order, to)
	}
	d.ids, d.order = out, order
}

// Align says which numbers of local must change so that both sides mean the same container by a number (local number ->
// number): a container ref has too takes ref's number, and one ref lacks takes a fresh number when ref has another
// container there, or when it is new and ref's history has used that number (an older version still takes a number for
// a container). Both sides are identified; base (nil: none) is what local had before.
func Align(local, ref, base *ContainerDoc, fresh func() int64) map[int64]int64 {
	out := map[int64]int64{}
	for _, n := range local.Numbers() {
		id := local.ID(n)
		if r, ok := ref.Find(id); ok {
			if r != n {
				out[n] = r
			}
			continue
		}
		isNew := true
		if base != nil {
			_, had := base.Find(id)
			isNew = !had
		}
		if ref.Has(n) || isNew && n > lastDefault && n <= ref.Ceiling() {
			out[n] = fresh()
		}
	}
	return out
}

// ---- the record of one profile ----

// Slot is what a profile's number stands for.
type Slot struct {
	ID     string `json:"id,omitempty"` // "" = data only, no container was seen there
	Synced int64  `json:"synced"`       // the number it has in the synced profile
	In     bool   `json:"in,omitempty"` // the server's history has had it: a version without it is a deletion
}

// Record is a profile's numbers. A number is never taken out of it: a container that is deleted keeps its own, so it
// can come back to it and no other one gets it. A slot with a negative number stands for a container that is carried
// along in pushes but has no number in this profile yet: the browser may give out any number meanwhile.
type Record struct {
	Slots map[int64]*Slot `json:"slots"`
	Top   int64           `json:"top,omitempty"` // no number up to this one is given out as a fresh one
}

// Above makes sure fresh numbers are above n.
func (r *Record) Above(n int64) {
	if !Reserved(n) && n != ListGap && n > r.Top {
		r.Top = n
	}
}

// Fresh is a number nothing has had.
func (r *Record) Fresh() int64 {
	for l, s := range r.Slots {
		r.Above(l)
		r.Above(s.Synced)
	}
	r.Above(lastDefault + 1)
	r.Top++
	return r.Top
}

// At is the slot of the profile's number n, made when there is none.
func (r *Record) At(n int64) *Slot {
	if r.Slots == nil {
		r.Slots = map[int64]*Slot{}
	}
	s := r.Slots[n]
	if s == nil {
		synced := n
		if _, taken := r.bySynced(n); taken {
			synced = r.Fresh()
		}
		r.Above(n)
		s = &Slot{Synced: synced}
		r.Slots[n] = s
	}
	return s
}

func (r *Record) bySynced(synced int64) (int64, bool) {
	for l, s := range r.Slots {
		if s.Synced == synced {
			return l, true
		}
	}
	return 0, false
}

// ByID is the profile's number of a container.
func (r *Record) ByID(id string) (int64, bool) {
	for l, s := range r.Slots {
		if l > 0 && id != "" && s.ID == id {
			return l, true
		}
	}
	return 0, false
}

// Hold keeps the synced number n for a container this profile does not have, and returns the one it is kept under.
func (r *Record) Hold(id string, n int64) int64 {
	next := int64(-1)
	for l, s := range r.Slots {
		if l < 0 && s.ID == id {
			return s.Synced
		}
		if l <= next {
			next = l - 1
		}
	}
	if l, ok := r.ByID(id); ok {
		return r.Slots[l].Synced
	}
	if r.Slots == nil {
		r.Slots = map[int64]*Slot{}
	}
	if _, taken := r.bySynced(n); taken {
		n = r.Fresh()
	}
	r.Above(n)
	r.Slots[next] = &Slot{ID: id, Synced: n}
	return n
}

// Placed drops what was held for a container that has a number now.
func (r *Record) Placed(id string) {
	for l, s := range r.Slots {
		if l < 0 && s.ID == id {
			delete(r.Slots, l)
		}
	}
}

// SetSynced gives the profile's number l the synced number; whatever had it gets a fresh one.
func (r *Record) SetSynced(l, synced int64) {
	s := r.At(l)
	if s.Synced == synced {
		return
	}
	r.Above(synced)
	if o, taken := r.bySynced(synced); taken && o != l {
		r.Slots[o].Synced = r.Fresh()
	}
	s.Synced = synced
}

// Synced is the synced number of the profile's number l.
func (r *Record) Synced(l int64) int64 {
	if Reserved(l) {
		return l
	}
	if s := r.Slots[l]; s != nil {
		return s.Synced
	}
	if _, taken := r.bySynced(l); !taken {
		return l
	}
	return r.At(l).Synced
}

// Local is the profile's number for a synced number of a version being applied. free says whether the profile never
// used a number.
func (r *Record) Local(synced int64, free func(int64) bool) int64 {
	if Reserved(synced) {
		return synced
	}
	r.Above(synced)
	if l, ok := r.bySynced(synced); ok {
		if l > 0 {
			return l
		}
		delete(r.Slots, l)
	}
	l := synced
	if r.Slots[l] != nil || !free(l) {
		l = r.Fresh()
	}
	r.At(l).Synced = synced
	return l
}

// Renumbered takes over new synced numbers (synced -> synced) for this profile's containers.
func (r *Record) Renumbered(ren map[int64]int64) {
	moves := map[int64]int64{}
	for from, to := range ren {
		r.Above(from)
		r.Above(to)
		l, ok := r.bySynced(from)
		if !ok {
			if r.Slots[from] != nil {
				continue
			}
			l = from
		}
		moves[l] = to
	}
	targets := map[int64]bool{}
	for l, to := range moves {
		r.At(l).Synced = to
		targets[to] = true
	}
	for l, s := range r.Slots {
		if _, moving := moves[l]; !moving && targets[s.Synced] {
			s.Synced = r.Fresh()
		}
	}
}

// SecondID is the id split gives the container it makes of the name at n.
func (d *ContainerDoc) SecondID(n int64) string { return weakID(n, d.name(n)) }
