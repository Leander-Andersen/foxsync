package snapshot

import (
	"bytes"
	"encoding/binary"
	"slices"
)

// scriptStore is where the browser keeps the content scripts that add-ons registered. The add-on for site fixes that
// comes with the browser fills it with a list that differs per browser version, and rewrites it at every start: its
// entries belong to the browser, those of other add-ons sync (DESIGN section 78).
const scriptStore = "extension-store/data.safe.bin"

// builtInScripts are the add-ons that come with the browser and register scripts.
var builtInScripts = [][]byte{[]byte("webcompat@mozilla.org/")}

type scriptEntry struct{ key, raw []byte } // raw: key and value as stored

// scriptDB is one named part of the store.
type scriptDB struct {
	head    []byte // name and flags as stored
	entries []scriptEntry
}

// parseScripts reads the store: a count of parts, each with an optional name, flags and a count of keys with a value.
// Lengths are 64 bits, little endian. ok is false for anything that is not read to its last byte.
func parseScripts(b []byte) (dbs []scriptDB, ok bool) {
	pos, bad := 0, false
	take := func(n uint64) []byte {
		if bad || n > uint64(len(b)-pos) {
			bad = true
			return nil
		}
		pos += int(n)
		return b[pos-int(n) : pos]
	}
	num := func() uint64 {
		if p := take(8); p != nil {
			return binary.LittleEndian.Uint64(p)
		}
		return 0
	}
	for n := num(); n > 0 && !bad; n-- {
		start := pos
		switch tag := take(1); {
		case bad || tag[0] > 1:
			return nil, false
		case tag[0] == 1:
			take(num())
		}
		take(4)
		db := scriptDB{head: b[start:pos]}
		for k := num(); k > 0 && !bad; k-- {
			start := pos
			key := take(num())
			take(num())
			db.entries = append(db.entries, scriptEntry{key, b[start:pos]})
		}
		dbs = append(dbs, db)
	}
	return dbs, !bad && pos == len(b)
}

func encodeScripts(dbs []scriptDB) []byte {
	out := binary.LittleEndian.AppendUint64(nil, uint64(len(dbs)))
	for _, db := range dbs {
		out = append(out, db.head...)
		out = binary.LittleEndian.AppendUint64(out, uint64(len(db.entries)))
		for _, e := range db.entries {
			out = append(out, e.raw...)
		}
	}
	return out
}

func builtInScript(e scriptEntry) bool {
	return slices.ContainsFunc(builtInScripts, func(id []byte) bool { return bytes.HasPrefix(e.key, id) })
}

// canonScripts is the store without the browser's own entries and without parts that are then empty.
func canonScripts(b []byte) []byte {
	dbs, ok := parseScripts(b)
	if !ok {
		return nil
	}
	var out []scriptDB
	for _, db := range dbs {
		if db.entries = slices.DeleteFunc(db.entries, builtInScript); len(db.entries) > 0 {
			out = append(out, db)
		}
	}
	slices.SortFunc(out, func(x, y scriptDB) int { return bytes.Compare(x.head, y.head) }) // stored in no order
	return encodeScripts(out)
}

// keepOwnScripts is the incoming store with this browser's own entries in place of the other browser's.
func keepOwnScripts(own, incoming []byte) []byte {
	mine, ok1 := parseScripts(own)
	dbs, ok2 := parseScripts(incoming)
	if !ok1 || !ok2 {
		return incoming
	}
	for i := range dbs {
		dbs[i].entries = slices.DeleteFunc(dbs[i].entries, builtInScript)
	}
	for _, m := range mine {
		m.entries = slices.DeleteFunc(m.entries, func(e scriptEntry) bool { return !builtInScript(e) })
		if len(m.entries) == 0 {
			continue
		}
		i := slices.IndexFunc(dbs, func(d scriptDB) bool { return bytes.Equal(d.head, m.head) })
		if i < 0 {
			dbs = append(dbs, m)
			continue
		}
		dbs[i].entries = append(dbs[i].entries, m.entries...)
		slices.SortFunc(dbs[i].entries, func(x, y scriptEntry) int { return bytes.Compare(x.key, y.key) })
	}
	return encodeScripts(dbs)
}
