package merge

import (
	"encoding/json"
	"slices"
	"strings"

	"foxsync/internal/snapshot"
)

func (m *merger) extensions(b, l, r map[string]*snapshot.ExtRecord) map[string]*snapshot.ExtRecord {
	out := map[string]*snapshot.ExtRecord{}
	eq := func(x, y *snapshot.ExtRecord) bool { return jsonEq(x, y) }
	for _, id := range keysOf(b, l, r) {
		bv, bok := b[id]
		lv, lok := l[id]
		rv, rok := r[id]
		switch threeWay(bok, lok, rok, lok && rok && eq(lv, rv), lok && bok && eq(lv, bv), rok && bok && eq(rv, bv)) {
		case "l":
			out[id] = lv
		case "r":
			out[id] = rv
		case "c":
			switch {
			case lok && !rok: // removed remotely, changed locally: keep it
				if m.lostBefore("extension", id, lv, m.localAt("extension", id)) {
					continue // unless the owner decided the removal over this very record
				}
				out[id] = lv
				m.conflict("extension", id, "local", nil)
			case rok && !lok:
				if m.lostBefore("extension", id, rv, m.remoteAt("extension", id)) {
					continue
				}
				out[id] = rv
				m.conflict("extension", id, "remote", nil)
			default:
				if !bok {
					bv = &snapshot.ExtRecord{}
				}
				out[id] = m.extRecord(id, bv, lv, rv)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// extRecord merges one extension both sides changed: the entry per field (so "disabled here" and
// "updated there" combine), the XPI as a file, the storage per file.
func (m *merger) extRecord(id string, b, l, r *snapshot.ExtRecord) *snapshot.ExtRecord {
	out := &snapshot.ExtRecord{}
	xe := func(p *snapshot.FileEntry) (snapshot.FileEntry, bool) {
		if p == nil {
			return snapshot.FileEntry{}, false
		}
		return *p, true
	}
	force := 0
	bx, bok := xe(b.XPI)
	lx, lok := xe(l.XPI)
	rx, rok := xe(r.XPI)
	switch threeWay(bok, lok, rok, lok && rok && sameFile(lx, rx), lok && bok && sameFile(lx, bx), rok && bok && sameFile(rx, bx)) {
	case "l":
		if rok && sameFile(lx, rx) {
			lx = laterMTime(lx, rx)
		}
		out.XPI = &lx
	case "r":
		out.XPI = &rx
	case "c":
		var w snapshot.FileEntry
		switch {
		case lok && !rok:
			w = lx
			m.conflict("extension-file", id+".xpi", "local", nil)
		case rok && !lok:
			w = rx
			m.conflict("extension-file", id+".xpi", "remote", nil)
		case !m.lostBefore("extension-file", id+".xpi", lx, m.clampL(lx.MTime)) && m.laterF(lx, rx):
			w = lx
			force = 1 // the add-on's version and the like follow the newer add-on file
			m.conflictAt("extension-file", id+".xpi", "local", rx, lx.MTime, rx.MTime)
		default:
			w = rx
			force = 2
			m.conflictAt("extension-file", id+".xpi", "remote", lx, rx.MTime, lx.MTime)
		}
		out.XPI = &w
	}
	// the extensions.json entry per field (so "disabled here" and "updated there" combine); a field both sides
	// changed follows the newer add-on file when the files differ, else the newest change
	entry := jobj{}
	ro := rawOpts{kind: "extension", lAt: m.localAt("extension", id), rAt: m.remoteAt("extension", id), m: m, force: force, noise: extNoise}
	for k, v := range m.mergeRawMap("extension:"+id, jobj(b.Entry), jobj(l.Entry), jobj(r.Entry), ro) {
		entry[k] = v
	}
	if len(entry) > 0 {
		out.Entry = entry
	}
	st := map[string]snapshot.FileEntry{}
	units := m.storageUnits(id, b, l, r)
	first := len(m.out)
	for _, k := range keysOf(b.Storage, l.Storage, r.Storage) {
		if side := units[k]; side != "" {
			m.takeSide(id, k, side, l, r, st)
			continue
		}
		bv, bok := b.Storage[k]
		lv, lok := l.Storage[k]
		rv, rok := r.Storage[k]
		switch m.threeWayFile(k, bv, bok, lv, lok, rv, rok) {
		case "l":
			if rok && sameFile(lv, rv) {
				lv = laterMTime(lv, rv)
			}
			st[k] = lv
		case "r":
			st[k] = rv
		case "c":
			switch {
			case lok && !rok:
				st[k] = lv
				m.conflict("extension-file", id+"/"+k, "local", nil)
			case rok && !lok:
				st[k] = rv
				m.conflict("extension-file", id+"/"+k, "remote", nil)
			case !m.lostBefore("extension-file", id+"/"+k, lv, m.clampL(lv.MTime)) && m.laterF(lv, rv):
				st[k] = lv
				m.conflictAt("extension-file", id+"/"+k, "local", rv, lv.MTime, rv.MTime)
			default:
				st[k] = rv
				m.conflictAt("extension-file", id+"/"+k, "remote", lv, rv.MTime, lv.MTime)
			}
		}
	}
	m.keepUnits(id, units, m.out[first:], l, r)
	if len(st) > 0 {
		out.Storage = st
	}
	return out
}

func isLSUsage(k string) bool { return strings.HasSuffix(k, "|ls/usage") }

// keepUnits puts the losing side's whole unit on one of the entries a unit's merge recorded (the database's when there
// is one), so that a later "use the other side" swaps the unit and not just the files that differed.
func (m *merger) keepUnits(id string, sides map[string]string, added []snapshot.ConflictEntry, l, r *snapshot.ExtRecord) {
	done := map[string]bool{}
	for _, databases := range []bool{true, false} {
		for i := range added {
			k, ok := strings.CutPrefix(added[i].Key, id+"/")
			side, unit := sides[k], StorageUnit(k)
			if !ok || side == "" || added[i].Kind != "extension-file" || done[unit] || databases && !strings.HasSuffix(k, ".sqlite") {
				continue
			}
			done[unit] = true
			loser := l
			if side == "local" {
				loser = r
			}
			for key, f := range loser.Storage {
				if StorageUnit(key) == unit {
					if added[i].Unit == nil {
						added[i].Unit = map[string]snapshot.FileEntry{}
					}
					added[i].Unit[key] = f
				}
			}
		}
	}
}

// StorageUnit names the files that are only valid together: an IndexedDB database and its blob files, the Cache storage, the
// localStorage. "" for a file that stands alone.
func StorageUnit(k string) string {
	attrs, rel, _ := strings.Cut(k, "|")
	top, rest, _ := strings.Cut(rel, "/")
	switch top {
	case "cache", "ls":
		return attrs + "|" + top
	case "idb":
		name, _, _ := strings.Cut(rest, "/")
		return attrs + "|idb/" + strings.TrimSuffix(strings.TrimSuffix(name, ".sqlite"), ".files")
	}
	return ""
}

// storageUnits finds the units that both sides changed and decides each as a whole: file by file, one computer's database
// ended up with the other's blob files (DESIGN section 63). It returns the side ("local", "remote") per key of those units.
func (m *merger) storageUnits(id string, b, l, r *snapshot.ExtRecord) map[string]string {
	type unit struct {
		keys         []string
		local, other bool
		lAt, rAt     int64
		lost         bool
	}
	us := map[string]*unit{}
	for _, k := range keysOf(b.Storage, l.Storage, r.Storage) {
		name := StorageUnit(k)
		if name == "" {
			continue
		}
		u := us[name]
		if u == nil {
			u = &unit{}
			us[name] = u
		}
		u.keys = append(u.keys, k)
		if isLSUsage(k) {
			continue // a number Firefox works out from data.sqlite and rewrites by itself: it follows that file
		}
		bv, bok := b.Storage[k]
		lv, lok := l.Storage[k]
		rv, rok := r.Storage[k]
		if lok == rok && (!lok || sameFile(lv, rv)) {
			continue
		}
		lch := lok != bok || lok && !sameFile(lv, bv)
		rch := rok != bok || rok && !sameFile(rv, bv)
		// a database that was only rewritten (vacuumed, stored by another version) was not changed by that side
		if lch && bok && lok && m.sameDB(bv, lv) {
			lch = false
		}
		if rch && bok && rok && m.sameDB(bv, rv) {
			rch = false
		}
		if lch && rch { // the rows decide, as for a database that stands alone
			switch m.threeWayFile(k, bv, bok, lv, lok, rv, rok) {
			case "l":
				rch = false
			case "r":
				lch = false
			}
		}
		if lch {
			u.local, u.lAt = true, max(u.lAt, m.clampL(lv.MTime))
			u.lost = u.lost || lok && m.lostBefore("extension-file", id+"/"+k, lv, m.clampL(lv.MTime))
		}
		if rch {
			u.other, u.rAt = true, max(u.rAt, m.clampR(rv.MTime))
		}
	}
	out := map[string]string{}
	for name, u := range us {
		if len(u.keys) < 2 || !u.local || !u.other {
			data, usage := name+"/data.sqlite", name+"/usage"
			if !slices.Contains(u.keys, data) || !slices.Contains(u.keys, usage) {
				continue
			}
			bv, bok := b.Storage[data]
			lv, lok := l.Storage[data]
			rv, rok := r.Storage[data]
			switch m.threeWayFile(data, bv, bok, lv, lok, rv, rok) {
			case "l":
				out[usage] = "local"
			case "r":
				out[usage] = "remote"
			}
			continue
		}
		side := "remote"
		if !u.lost && u.lAt > u.rAt {
			side = "local"
		}
		for _, k := range u.keys {
			out[k] = side
		}
	}
	return out
}

// takeSide puts one side's version of a storage file into st and records the other's when it differs.
func (m *merger) takeSide(id, k, side string, l, r *snapshot.ExtRecord, st map[string]snapshot.FileEntry) {
	lv, lok := l.Storage[k]
	rv, rok := r.Storage[k]
	win, wok, lose, xok := rv, rok, lv, lok
	if side == "local" {
		win, wok, lose, xok = lv, lok, rv, rok
	}
	if wok {
		st[k] = win
	}
	switch {
	case isLSUsage(k) || wok && xok && m.sameDB(win, lose): // nothing anybody could choose between
	case wok && xok && !sameFile(win, lose):
		m.conflictAt("extension-file", id+"/"+k, side, lose, win.MTime, lose.MTime)
	case !wok && xok:
		m.conflictAt("extension-file", id+"/"+k, side, lose, 0, lose.MTime)
	}
}

var _ = json.Marshal
