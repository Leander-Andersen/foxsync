package merge

// Which entries of containers.json are the same container (DESIGN section 68). Firefox numbers containers on every
// computer by itself, so two computers that each make one give both the same number.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
)

// reservedContext: Firefox numbers its hidden containers from 4294967295 downwards. They are never renumbered.
const reservedContext = 4294967000

const lastDefault = 4

// Reserved says whether n is not a number of a container the user can have: it is never translated.
func Reserved(n int64) bool { return n <= 0 || n >= reservedContext }

// ContainerDoc is a parsed containers.json.
type ContainerDoc struct {
	top   jobj
	ids   map[int64]json.RawMessage
	order []int64
}

// ParseContainers reads a containers.json; empty input is a file without containers.
func ParseContainers(src []byte) (*ContainerDoc, error) {
	o, err := parseObj(src)
	if err != nil {
		return nil, err
	}
	d := &ContainerDoc{top: o, ids: map[int64]json.RawMessage{}}
	var arr []json.RawMessage
	if raw, ok := o["identities"]; ok {
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, err
		}
	}
	for _, e := range arr {
		var h struct {
			ID *int64 `json:"userContextId"`
		}
		if json.Unmarshal(e, &h) != nil || h.ID == nil {
			return nil, fmt.Errorf("identity without userContextId")
		}
		if _, dup := d.ids[*h.ID]; !dup {
			d.order = append(d.order, *h.ID)
		}
		d.ids[*h.ID] = e
	}
	delete(o, "identities")
	return d, nil
}

// Numbers are the container numbers of the file, without Firefox's reserved ones.
func (d *ContainerDoc) Numbers() []int64 {
	var out []int64
	for id := range d.ids {
		if id < reservedContext {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// Ceiling is the highest number the file has used.
func (d *ContainerDoc) Ceiling() int64 {
	var max int64
	_ = json.Unmarshal(d.top["lastUserContextId"], &max)
	for _, id := range d.Numbers() {
		if id > max {
			max = id
		}
	}
	return max
}

// l10n names of Firefox versions before the ids of today.
var oldL10n = map[string]string{
	"userContextPersonal.label": "user-context-personal", "userContextWork.label": "user-context-work",
	"userContextBanking.label": "user-context-banking", "userContextShopping.label": "user-context-shopping",
}

// name is what makes a container "the same" on two computers: its name, or for Firefox's own ones their l10n id.
func (d *ContainerDoc) name(id int64) string {
	var h struct {
		Name string `json:"name"`
		ID   string `json:"l10nId"`
		Old  string `json:"l10nID"`
	}
	_ = json.Unmarshal(d.ids[id], &h)
	switch {
	case h.Name != "":
		return "n:" + h.Name
	case h.ID != "":
		return "l:" + h.ID
	case h.Old != "":
		if n := oldL10n[h.Old]; n != "" {
			return "l:" + n
		}
		return "l:" + h.Old
	}
	return ""
}

// SameContainers says which local numbers must change so that a number means one container on both sides: known are the
// numbers both sides got from their common history (the base), floor the highest number that history used. The result
// is local number -> synced number, one-to-one, without the numbers that stay. The remote side always keeps its own.
func SameContainers(known map[int64]bool, floor int64, local, remote *ContainerDoc) map[int64]int64 {
	out := map[int64]int64{}
	isNew := func(id int64) bool { return id < reservedContext && !known[id] }
	paired := map[int64]bool{} // local numbers that have their partner
	taken := map[int64]bool{}  // remote numbers that have their partner
	for _, id := range local.Numbers() {
		// numbers up to 4 are Firefox's default containers on every computer, also when one side edited its copy
		if _, ok := remote.ids[id]; ok && isNew(id) && (id <= lastDefault || local.name(id) == remote.name(id)) {
			paired[id], taken[id] = true, true
		}
	}
	byName := func(d *ContainerDoc, done map[int64]bool) map[string][]int64 {
		m := map[string][]int64{}
		for _, id := range d.Numbers() {
			if n := d.name(id); n != "" && isNew(id) && !done[id] {
				m[n] = append(m[n], id)
			}
		}
		return m
	}
	rs := byName(remote, taken)
	for n, ls := range byName(local, paired) {
		if len(ls) == 1 && len(rs[n]) == 1 {
			paired[ls[0]] = true
			if ls[0] != rs[n][0] {
				out[ls[0]] = rs[n][0]
			}
		}
	}
	next := max(floor, local.Ceiling(), remote.Ceiling())
	// a number the history has used can still mean the old container on another computer, so no new one takes it
	used := max(floor, remote.Ceiling())
	for _, id := range local.Numbers() {
		if _, clash := remote.ids[id]; isNew(id) && !paired[id] && (clash || id <= used && id > lastDefault) {
			next++
			out[id] = next
		}
	}
	return out
}

// Renumber rewrites the numbers of the containers by m, all at once. It reports whether any container changed.
func (d *ContainerDoc) Renumber(m map[int64]int64) bool {
	ids := map[int64]json.RawMessage{}
	changed := false
	for id, e := range d.ids {
		to, ok := m[id]
		if !ok || to == id || id >= reservedContext {
			if _, taken := ids[id]; !taken {
				ids[id] = e
			}
			continue
		}
		o, err := parseObj(e)
		if err != nil {
			ids[id] = e
			continue
		}
		o["userContextId"] = json.RawMessage(strconv.FormatInt(to, 10))
		ids[to], _ = json.Marshal(o)
		changed = true
	}
	if !changed {
		return false
	}
	d.ids = ids
	d.order = d.order[:0]
	for id := range ids {
		d.order = append(d.order, id)
	}
	slices.Sort(d.order)
	return true
}

// Take adds the container that has number id in from (which may replace one).
func (d *ContainerDoc) Take(from *ContainerDoc, id int64) {
	if _, ok := d.ids[id]; !ok {
		d.order = append(d.order, id)
	}
	d.ids[id] = from.ids[id]
}

// Has says whether the file has a container with this number.
func (d *ContainerDoc) Has(id int64) bool { _, ok := d.ids[id]; return ok }

// Marshal writes the file; lastUserContextId never stays below a number in use.
func (d *ContainerDoc) Marshal() []byte {
	arr := make([]json.RawMessage, 0, len(d.order))
	for _, id := range d.order {
		arr = append(arr, d.ids[id])
	}
	o := jobj{}
	for k, v := range d.top {
		o[k] = v
	}
	o["identities"], _ = json.Marshal(arr)
	o["lastUserContextId"], _ = json.Marshal(d.Ceiling())
	b, _ := json.Marshal(o)
	return b
}

// Translate gives every container the number f says. It reports whether any changed.
func (d *ContainerDoc) Translate(f func(int64) int64) bool {
	m := map[int64]int64{}
	for _, id := range d.Numbers() {
		m[id] = f(id)
	}
	return d.Renumber(m)
}

// Entry is the container with number id, nil when there is none.
func (d *ContainerDoc) Entry(id int64) json.RawMessage { return d.ids[id] }

// Add puts an entry in, unless its number is taken.
func (d *ContainerDoc) Add(e json.RawMessage) {
	var h struct {
		ID *int64 `json:"userContextId"`
	}
	if json.Unmarshal(e, &h) != nil || h.ID == nil || d.Has(*h.ID) {
		return
	}
	d.ids[*h.ID] = e
	d.order = append(d.order, *h.ID)
}

// Last is the file's lastUserContextId: Firefox gives the next new container the number after it.
func (d *ContainerDoc) Last() int64 {
	var n int64
	_ = json.Unmarshal(d.top["lastUserContextId"], &n)
	return n
}

// Raise lifts lastUserContextId to at least n. It reports whether it changed.
func (d *ContainerDoc) Raise(n int64) bool {
	if n <= d.Last() {
		return false
	}
	d.top["lastUserContextId"] = json.RawMessage(strconv.FormatInt(n, 10))
	return true
}

// Named says whether id has the same identity (name or l10n id) as container other of o.
func (d *ContainerDoc) Named(id int64, o *ContainerDoc, other int64) bool {
	return d.name(id) != "" && d.name(id) == o.name(other)
}
