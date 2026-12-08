package merge

import (
	"encoding/json"
	"strconv"
)

// rawOpts says how a map of raw JSON values is decided where both sides changed one key.
type rawOpts struct {
	kind     string // conflict kind recorded: "keyed-json" or "extension"
	lAt, rAt int64  // when the local and the remote side changed (newest wins)
	force    int    // 1: local wins every conflict, 2: remote does (a value that must follow another decision)
	m        *merger
	deep     bool // both sides changed one JSON object: merge its fields too (one level)
	noise    map[string]bool
}

func (ro rawOpts) localWins(key string, lv, rv any) bool {
	switch ro.force {
	case 1:
		return true
	case 2:
		return false
	}
	if ro.m != nil {
		return ro.m.localWinsAt(ro.kind, key, ro.lAt, ro.rAt, lv, rv)
	}
	return newest(ro.lAt, ro.rAt, lv, rv)
}

// extNoise are add-on entry fields every computer writes for itself (when it installed or updated the add-on): two
// computers that updated the same add-on independently differ in them without any real disagreement.
var extNoise = map[string]bool{"installDate": true, "updateDate": true, "signedDate": true, "lastModifiedTime": true}

// IsExtNoise says whether an add-on entry field is one of the dates each computer writes for itself.
func IsExtNoise(k string) bool { return extNoise[k] }

func asObj(raw json.RawMessage) (jobj, bool) {
	o := jobj{}
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &o) != nil {
		return nil, false
	}
	return o, true
}

// mergeRawMap three-way merges a map of raw JSON values per key. A key changed on one side only is taken; the same
// change on both is no conflict; a key changed on both differently is decided by ro (newest wins) and recorded.
func (m *merger) mergeRawMap(path string, b, l, r jobj, ro rawOpts) jobj {
	out := jobj{}
	eq := func(x, y json.RawMessage) bool { return compact(x) == compact(y) }
	for _, k := range keysOf(b, l, r) {
		bv, bok := b[k]
		lv, lok := l[k]
		rv, rok := r[k]
		switch threeWay(bok, lok, rok, lok && rok && eq(lv, rv), lok && bok && eq(lv, bv), rok && bok && eq(rv, bv)) {
		case "l":
			out[k] = lv
		case "r":
			out[k] = rv
		case "c":
			key := path + "#" + k
			switch {
			case ro.noise[k]: // no entry: take the later date
				switch {
				case lok && !rok:
					out[k] = lv
				case rok && !lok:
					out[k] = rv
				default:
					ln, _ := strconv.ParseFloat(string(lv), 64)
					rn, _ := strconv.ParseFloat(string(rv), 64)
					if ln >= rn {
						out[k] = lv
					} else {
						out[k] = rv
					}
				}
			case lok && !rok: // changed here, removed there: keep the changed one
				out[k] = lv
				m.conflictAt(ro.kind, key, "local", nil, ro.lAt, ro.rAt)
			case rok && !lok:
				out[k] = rv
				m.conflictAt(ro.kind, key, "remote", nil, ro.rAt, ro.lAt)
			default:
				if ro.deep {
					lo, lobj := asObj(lv)
					rob, robj := asObj(rv)
					bo, bobj := asObj(bv)
					if lobj && robj && (bobj || !bok) {
						if !bobj {
							bo = jobj{}
						}
						sub := ro
						sub.deep = false
						merged := m.mergeRawMap(key, bo, lo, rob, sub)
						out[k], _ = json.Marshal(merged)
						continue
					}
				}
				if ro.localWins(key, lv, rv) {
					out[k] = lv
					m.conflictAt(ro.kind, key, "local", json.RawMessage(compact(rv)), ro.lAt, ro.rAt)
				} else {
					out[k] = rv
					m.conflictAt(ro.kind, key, "remote", json.RawMessage(compact(lv)), ro.rAt, ro.lAt)
				}
			}
		}
	}
	return out
}
