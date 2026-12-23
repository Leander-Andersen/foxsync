package merge

import (
	"bytes"
	"encoding/json"
	"foxsync/internal/chromium"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

func keyedJSONKind(path string) string {
	switch path {
	case "containers.json", "handlers.json":
		return path
	}
	return ""
}

type jobj = map[string]json.RawMessage

func parseObj(b []byte) (jobj, error) {
	o := jobj{}
	if len(bytes.TrimSpace(b)) == 0 {
		return o, nil
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return nil, err
	}
	return o, nil
}

func compact(v json.RawMessage) string {
	var c bytes.Buffer
	if json.Compact(&c, v) != nil {
		return string(v)
	}
	return c.String()
}

// containers.json: {"version":N,"lastUserContextId":N,"identities":[{"userContextId":N,...}]}
func (m *merger) mergeContainers(b, l, r []byte) ([]byte, error) {
	var docs [3]*ContainerDoc
	for i, src := range [][]byte{b, l, r} {
		d, err := ParseContainers(src)
		if err != nil {
			return nil, err
		}
		docs[i] = d
	}
	base, local, remote := docs[0], docs[1], docs[2]
	// by id: after this a number means one container in all three, so the entries are merged by number
	ren := map[int64]int64{}
	if !m.o.PlainContainers {
		base.Identify(nil, true)
		local.Identify(base, true)
		remote.Identify(base, true)
		Settle(base, local, remote)
		top := max(base.Ceiling(), local.Ceiling(), remote.Ceiling(), lastDefault+1)
		fresh := func() int64 { top++; return top }
		ren = Align(local, remote, base, fresh)
		local.Renumber(ren)
		base.follow(local, remote)
		for _, d := range docs {
			d.Stamp(false)
		}
	}
	var idents [3]jobj
	var lastMax int64 // derived counter: never lower than any side's
	for i, d := range docs {
		idents[i] = jobj{}
		for id, e := range d.ids {
			idents[i][strconv.FormatInt(id, 10)] = e
		}
		lastMax = max(lastMax, d.Ceiling())
	}
	for _, d := range docs {
		delete(d.top, "lastUserContextId") // the highest one, above: not a thing to decide or to report
	}
	top := m.mergeRawMap("containers.json", base.top, local.top, remote.top, m.keyedOpts(false))
	top["lastUserContextId"], _ = json.Marshal(lastMax)
	merged := m.mergeRawMap("containers.json", idents[0], idents[1], idents[2], m.keyedOpts(true))
	ids := keysOf(merged)
	sort.Slice(ids, func(i, j int) bool {
		a, _ := strconv.ParseInt(ids[i], 10, 64)
		b, _ := strconv.ParseInt(ids[j], 10, 64)
		return a < b
	})
	arr := make([]json.RawMessage, 0, len(ids))
	for _, id := range ids {
		arr = append(arr, merged[id])
	}
	if !m.o.PlainContainers {
		for i, e := range arr {
			one := &ContainerDoc{ids: map[int64]json.RawMessage{1: e}}
			one.Stamp(true)
			arr[i] = one.ids[1]
		}
	}
	top["identities"], _ = json.Marshal(arr)
	out, err := json.Marshal(top)
	if err == nil && len(ren) > 0 {
		m.renumber = ren
	}
	return out, err
}

// handlers.json: {"defaultHandlersVersion":{..},"mimeTypes":{type:{..}},"schemes":{scheme:{..}}}
func (m *merger) mergeHandlers(b, l, r []byte) ([]byte, error) {
	var docs [3]jobj
	var sub [3][2]jobj
	sections := []string{"mimeTypes", "schemes"}
	for i, src := range [][]byte{b, l, r} {
		o, err := parseObj(src)
		if err != nil {
			return nil, err
		}
		for j, sec := range sections {
			sub[i][j] = jobj{}
			if raw, ok := o[sec]; ok {
				if err := json.Unmarshal(raw, &sub[i][j]); err != nil {
					return nil, err
				}
				delete(o, sec)
			}
		}
		docs[i] = o
	}
	top := m.mergeRawMap("handlers.json", docs[0], docs[1], docs[2], m.keyedOpts(false))
	for j, sec := range sections {
		s := m.mergeRawMap("handlers.json/"+sec, sub[0][j], sub[1][j], sub[2][j], m.keyedOpts(true))
		if len(s) > 0 || len(sub[1][j]) > 0 || len(sub[2][j]) > 0 {
			top[sec], _ = json.Marshal(s)
		}
	}
	return json.Marshal(top)
}

// keyedOpts: containers.json and handlers.json are decided per entry, newest file wins.
func (m *merger) keyedOpts(deep bool) rawOpts {
	return rawOpts{kind: "keyed-json", lAt: m.clampL(m.kAt[0]), rAt: m.clampR(m.kAt[1]), deep: deep, m: m}
}

func canonJSON(b []byte) string {
	var v any
	if json.Unmarshal(b, &v) != nil {
		return string(b)
	}
	c, _ := json.Marshal(v)
	return string(c)
}

// keyedFile merges a keyed-JSON file. ok=false means "could not, treat as opaque".
func (m *merger) keyedFile(path, kind string, bv snapshot.FileEntry, bok bool, lv, rv snapshot.FileEntry) (snapshot.FileEntry, bool) {
	var bb []byte
	var err error
	if bok {
		if bb, err = m.readFile(bv); err != nil {
			return snapshot.FileEntry{}, false
		}
	}
	lb, err1 := m.readFile(lv)
	rb, err2 := m.readFile(rv)
	if err1 != nil || err2 != nil {
		return snapshot.FileEntry{}, false
	}
	if kind == "containers.json" && !m.o.PlainContainers {
		// a damaged side never replaces a good one
		if _, err := ReadContainers(lb); err != nil {
			return rv, true
		}
		if _, err := ReadContainers(rb); err != nil {
			return lv, true
		}
		if _, err := ReadContainers(bb); err != nil {
			bb = nil
		}
		canon := func(src []byte) []byte {
			d, err := ReadContainers(src)
			if err != nil {
				return src
			}
			d.Canonical()
			for _, n := range d.Numbers() {
				d.edit(n, func(jobj) {})
			}
			return d.Marshal()
		}
		lb, rb = canon(lb), canon(rb)
		if bb != nil {
			bb = canon(bb)
		}
	}
	var out []byte
	m.kAt = [2]int64{lv.MTime, rv.MTime}
	saved := len(m.out)
	if kind == "containers.json" {
		out, err = m.mergeContainers(bb, lb, rb)
	} else {
		out, err = m.mergeHandlers(bb, lb, rb)
	}
	if err != nil {
		m.out = m.out[:saved]
		return snapshot.FileEntry{}, false
	}
	mt := max(lv.MTime, rv.MTime)
	switch c := canonJSON(out); {
	case c == canonJSON(lb):
		return lv, true
	case c == canonJSON(rb):
		return rv, true
	}
	return m.putFile(out, lv.Mode, mt), true
}

// history merges places.sqlite: later file wins, plus a union of the loser's history rows.
// ok=false (unknown schema, differing schemas, any failure) falls back to the opaque rule.
func (m *merger) history(path string, lv, rv snapshot.FileEntry) (snapshot.FileEntry, bool) {
	return m.historyWith(lv, rv, func(w, l, o string) ([]string, error) {
		hs, err := places.MergeHistory(w, l, o)
		return hs.Clashes, err
	})
}

// chromeHistory is history for the History database of a Chromium-family profile (DESIGN section 53.5).
func (m *merger) chromeHistory(lv, rv snapshot.FileEntry) (snapshot.FileEntry, bool) {
	return m.historyWith(lv, rv, func(w, l, o string) ([]string, error) {
		_, err := chromium.MergeHistory(w, l, o)
		return nil, err
	})
}

func (m *merger) historyWith(lv, rv snapshot.FileEntry, union func(winner, loser, out string) ([]string, error)) (snapshot.FileEntry, bool) {
	winLocal := m.laterF(lv, rv)
	win, lose := lv, rv
	if !winLocal {
		win, lose = rv, lv
	}
	wb, err1 := m.readFile(win)
	lb, err2 := m.readFile(lose)
	if err1 != nil || err2 != nil {
		return snapshot.FileEntry{}, false
	}
	base := m.o.TmpDir
	if base != "" {
		if err := fsutil.MkdirPrivate(base); err != nil {
			return snapshot.FileEntry{}, false
		}
	}
	dir, err := os.MkdirTemp(base, "foxsync-hist-")
	if err != nil {
		return snapshot.FileEntry{}, false
	}
	defer os.RemoveAll(dir)
	wp, lp, op := filepath.Join(dir, "w"), filepath.Join(dir, "l"), filepath.Join(dir, "o")
	if os.WriteFile(wp, wb, 0o600) != nil || os.WriteFile(lp, lb, 0o600) != nil {
		return snapshot.FileEntry{}, false
	}
	if notes, err := union(wp, lp, op); err == nil {
		m.notes = append(m.notes, notes...)
	} else {
		return snapshot.FileEntry{}, false
	}
	merged, err := os.ReadFile(op)
	if err != nil {
		return snapshot.FileEntry{}, false
	}
	// No entry: the union keeps every visit, the address bar's input history and the keywords of both sides. (Keeping
	// the losing file as an entry pinned a whole places.sqlite per merged snapshot in retention: 2.4 to 4.3 GB a month,
	// DESIGN 50.10.)
	return m.putFile(merged, win.Mode, max(lv.MTime, rv.MTime)), true
}
