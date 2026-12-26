package merge

// Which entries of containers.json are the same container (DESIGN section 68). Firefox numbers containers on every
// computer by itself, so foxsync gives each one a permanent id: a field of the entry in snapshots, never in the
// browser's own file. Numbers are only where a container sits in one profile or one snapshot.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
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

// ReadContainers is ParseContainers for a whole file of a browser or a snapshot: one that is empty or has no list of
// identities is damaged. Firefox always lists its own containers.
func ReadContainers(src []byte) (*ContainerDoc, error) {
	o, err := parseObj(src)
	if err != nil {
		return nil, err
	}
	var arr []json.RawMessage
	if json.Unmarshal(o["identities"], &arr) != nil || arr == nil {
		return nil, fmt.Errorf("no list of containers")
	}
	return ParseContainers(src)
}

// snapshotVersion is the newest file version a snapshot's list claims: every Firefox reads it (a newer one brings it
// up to date itself), while an older one clears everything when it meets a version it does not know.
const snapshotVersion = 5

// sitesKey holds Firefox's "open this site in that container", by the numbers of this computer. It never syncs.
const sitesKey = "siteAssociations"

var defaultL10n = [...]string{1: "user-context-personal", 2: "user-context-work", 3: "user-context-banking", 4: "user-context-shopping"}

// bare says whether entry n has no name, and whether it has no l10nId either (Firefox 162's own containers).
func (d *ContainerDoc) bare(n int64) (noName, noL10n bool) {
	var h struct {
		Name string `json:"name"`
		A    string `json:"l10nId"`
		B    string `json:"l10nID"`
	}
	_ = json.Unmarshal(d.ids[n], &h)
	return h.Name == "", h.A+h.B == ""
}

func (d *ContainerDoc) edit(n int64, f func(jobj)) {
	if o, err := parseObj(d.ids[n]); err == nil && d.ids[n] != nil {
		f(o)
		d.ids[n], _ = json.Marshal(o)
	}
}

// Canonical turns a browser's list into the form of a snapshot, the same whatever Firefox wrote it: Firefox's own
// containers carry their l10nId, the version is one every Firefox reads, and no site associations.
func (d *ContainerDoc) Canonical() {
	for _, n := range d.Numbers() {
		noName, noL10n := d.bare(n)
		d.edit(n, func(o jobj) {
			if n <= lastDefault && noName && noL10n {
				o["l10nId"], _ = json.Marshal(defaultL10n[n])
			}
		})
	}
	var v int64
	if json.Unmarshal(d.top["version"], &v) == nil && v > snapshotVersion {
		d.top["version"] = json.RawMessage(strconv.Itoa(snapshotVersion))
	}
	delete(d.top, sitesKey)
}

// defaultNames is what Firefox's own containers are called once they need a name of their own, in every language.
var defaultNames = map[string]string{
	"user-context-personal": "Personal", "user-context-work": "Work",
	"user-context-banking": "Banking", "user-context-shopping": "Shopping",
}

// Label gives one of Firefox's own containers that sits above 4 a real name: Firefox 162 shows nothing for an l10nId
// there, and takes it out when it brings an older list up to date. d must have the numbers of a snapshot.
func (d *ContainerDoc) Label() {
	for _, n := range d.Numbers() {
		if noName, _ := d.bare(n); n <= lastDefault || !noName {
			continue
		}
		noted := d.named(n)
		own := d.name(n)
		l10n, ok := strings.CutPrefix(own, "l:")
		name := defaultNames[l10n]
		if !ok || name == "" {
			continue
		}
		d.edit(n, func(o jobj) {
			o["name"], _ = json.Marshal(name)
			delete(o, "l10nId")
			delete(o, "l10nID")
			if noted == own {
				o[nameField], _ = json.Marshal("n:" + name)
			}
		})
	}
}

// LocalForm turns d into what the browser that wrote old knows: its file version, its form of its own containers and
// its own site associations.
func (d *ContainerDoc) LocalForm(old *ContainerDoc, synced func(int64) int64) {
	var v int64
	_ = json.Unmarshal(old.top["version"], &v)
	plain := v > snapshotVersion // no l10nId: what its own unedited containers look like says it best
	for _, n := range old.Numbers() {
		if noName, noL10n := old.bare(n); n <= lastDefault && noName {
			plain = noL10n
			break
		}
	}
	// one that was named for its number in the snapshot is Firefox's own again where this computer has it at home
	for _, n := range d.Numbers() {
		if noName, _ := old.bare(n); n > lastDefault || synced(n) <= lastDefault || !noName || d.name(n) != "n:"+defaultNames[defaultL10n[n]] {
			continue
		}
		d.edit(n, func(o jobj) {
			delete(o, "name")
			o["l10nId"], _ = json.Marshal(defaultL10n[n])
		})
	}
	for _, n := range d.Numbers() {
		if noName, _ := d.bare(n); plain && n <= lastDefault && noName {
			d.edit(n, func(o jobj) {
				delete(o, "l10nId")
				delete(o, "l10nID")
			})
		}
	}
	for _, k := range []string{"version", sitesKey} {
		if old.top[k] != nil {
			d.top[k] = old.top[k]
		} else {
			delete(d.top, k)
		}
	}
	// as the browser does when it deletes a container: no site stays tied to one that is gone
	var sites map[string]json.RawMessage
	if json.Unmarshal(d.top[sitesKey], &sites) != nil {
		return
	}
	dropped := false
	for host, raw := range sites {
		var to struct {
			N int64 `json:"userContextId"`
		}
		if json.Unmarshal(raw, &to) == nil && old.ids[to.N] != nil && d.ids[to.N] == nil {
			delete(sites, host)
			dropped = true
		}
	}
	if dropped {
		d.top[sitesKey], _ = json.Marshal(sites)
	}
}

// ListGap is what foxsync raises a browser's lastUserContextId to when it writes the list: a browser that starts its
// list over counts from 5 again and is noticed as long as it has not made that many containers. It is no number of a
// container, so it never travels in a snapshot (Unfloor).
const ListGap = 1000

// Unfloor takes ListGap back out of the counter: it becomes the highest number listed.
func (d *ContainerDoc) Unfloor() {
	if d.Last() != ListGap {
		return
	}
	var top int64
	for _, n := range d.Numbers() {
		top = max(top, n)
	}
	d.top["lastUserContextId"] = json.RawMessage(strconv.FormatInt(top, 10))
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

// Has says whether the file has a container with this number.
func (d *ContainerDoc) Has(id int64) bool { _, ok := d.ids[id]; return ok }

// Marshal writes the file; lastUserContextId never stays below a number in use.
func (d *ContainerDoc) Marshal() []byte {
	slices.Sort(d.order)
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

// EntryAs is the browser's form of the container with number n under the number to: without foxsync's fields.
func (d *ContainerDoc) EntryAs(n, to int64) json.RawMessage {
	o, err := parseObj(d.ids[n])
	if err != nil {
		return nil
	}
	delete(o, IDField)
	delete(o, nameField)
	o["userContextId"] = json.RawMessage(strconv.FormatInt(to, 10))
	b, _ := json.Marshal(o)
	return b
}

// EntryAt is the entry of number n as it is, under the number to.
func (d *ContainerDoc) EntryAt(n, to int64) json.RawMessage {
	o, err := parseObj(d.ids[n])
	if err != nil {
		return nil
	}
	o["userContextId"] = json.RawMessage(strconv.FormatInt(to, 10))
	b, _ := json.Marshal(o)
	return b
}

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
