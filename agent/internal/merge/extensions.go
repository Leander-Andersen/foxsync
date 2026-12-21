package merge

import (
	"encoding/json"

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
	for _, k := range keysOf(b.Storage, l.Storage, r.Storage) {
		bv, bok := b.Storage[k]
		lv, lok := l.Storage[k]
		rv, rok := r.Storage[k]
		switch threeWay(bok, lok, rok, lok && rok && sameFile(lv, rv), lok && bok && sameFile(lv, bv), rok && bok && sameFile(rv, bv)) {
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
	if len(st) > 0 {
		out.Storage = st
	}
	return out
}

var _ = json.Marshal
