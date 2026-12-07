// Package merge is the 3-way merge engine (DESIGN section 4): it merges the manifests of one
// layer, (base, local, remote) -> merged, without touching the network or the profile.
//
// Rules: prefs per key; bookmarks per guid with tombstones; extensions per id (and per field of
// the extensions.json entry, per storage file); keyed JSON per entry (containers.json by
// userContextId, handlers.json by mime type / scheme); other files opaque (one side changed ->
// take it; both -> later mtime wins). places.sqlite additionally gets a union of the losing
// side's history rows. Whenever both sides changed the same thing differently, the loser is
// recorded in the merged manifest's Conflicts, so nothing is silently lost.
//
// Ties without a clock (prefs have no timestamp) go to the local side: the device that pushes
// last is the later one in server time. A deletion never beats a modification.
package merge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"foxsync/internal/snapshot"
)

// Store gives the merge access to blob content and lets it content-address new blobs.
type Store interface {
	Get(id string) ([]byte, error) // verified plaintext of a chunk
	ID(pt []byte) string           // blob id of a plaintext chunk
}

type Options struct {
	Store Store
	Now   int64 // unix seconds, stamped on conflict entries and tombstones
	// MaxChunk is the largest plaintext chunk (crypt.ChunkSize).
	MaxChunk int
	// TmpDir is where scratch files with decrypted content go (a private directory under the data
	// dir). Empty: the system temp directory (tests only).
	TmpDir string
}

type Result struct {
	Manifest *snapshot.Manifest
	NewBlobs map[string][]byte // id -> plaintext, to be uploaded before the commit
	New      []snapshot.ConflictEntry
}

type merger struct {
	o       Options
	newBlob map[string][]byte
	out     []snapshot.ConflictEntry
}

func (m *merger) conflict(kind, key, kept string, other any) {
	b, _ := json.Marshal(other)
	m.out = append(m.out, snapshot.ConflictEntry{Kind: kind, Key: key, Kept: kept, Other: b, At: m.o.Now})
}

// Merge merges layer manifests. base may be nil (no common ancestor: everything is "added").
func Merge(base, local, remote *snapshot.Manifest, o Options) (*Result, error) {
	if o.MaxChunk == 0 {
		o.MaxChunk = 8 << 20
	}
	if base == nil {
		base = &snapshot.Manifest{}
	}
	if local == nil || remote == nil {
		return nil, fmt.Errorf("merge needs local and remote")
	}
	m := &merger{o: o, newBlob: map[string][]byte{}}
	// the writer stamps the merged manifest (version 2 identity) before it is committed
	out := &snapshot.Manifest{V: remote.V, Layer: remote.Layer, Files: map[string]snapshot.FileEntry{}}
	if out.V == 0 {
		out.V = snapshot.ManifestVersion
	}
	if out.Layer == "" {
		out.Layer = local.Layer
	}
	out.Prefs = m.prefs(base.Prefs, local.Prefs, remote.Prefs)
	out.Bookmarks = m.bookmarks(base.Bookmarks, local.Bookmarks, remote.Bookmarks)
	out.Extensions = m.extensions(base.Extensions, local.Extensions, remote.Extensions)
	out.ExtSchema = max(local.ExtSchema, remote.ExtSchema)
	out.Look = m.look(base.Look, local.Look, remote.Look)
	var err error
	if out.Files, err = m.files(base.Files, local.Files, remote.Files); err != nil {
		return nil, err
	}
	out.Conflicts = mergeConflictLists(base.Conflicts, remote.Conflicts, local.Conflicts, m.out)
	return &Result{Manifest: out, NewBlobs: m.newBlob, New: m.out}, nil
}

const maxConflicts = 500

// mergeConflictLists accumulates the recorded conflicts of both sides plus the new entries, three-way like the data:
// an entry that was in base but is gone from either side was resolved there ("Keep current" / "Use other side"), so
// it stays gone. Without that, a computer still carrying the old list put every resolved conflict back on its next
// sync. Exact duplicates are dropped and the list is capped to the newest entries.
func mergeConflictLists(base, remote, local, fresh []snapshot.ConflictEntry) []snapshot.ConflictEntry {
	key := func(c snapshot.ConflictEntry) string {
		return c.Kind + "\x00" + c.Key + "\x00" + c.Kept + "\x00" + string(c.Other)
	}
	set := func(l []snapshot.ConflictEntry) map[string]bool {
		m := map[string]bool{}
		for _, c := range l {
			m[key(c)] = true
		}
		return m
	}
	inBase, inRemote, inLocal := set(base), set(remote), set(local)
	var out []snapshot.ConflictEntry
	seen := map[string]bool{}
	add := func(c snapshot.ConflictEntry) {
		k := key(c)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, c)
	}
	for _, l := range [][]snapshot.ConflictEntry{remote, local} {
		for _, c := range l {
			k := key(c)
			if inBase[k] && (!inRemote[k] || !inLocal[k]) {
				continue // resolved on one side since base
			}
			add(c)
		}
	}
	for _, c := range fresh {
		add(c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	if len(out) > maxConflicts {
		out = out[len(out)-maxConflicts:]
	}
	return out
}

// threeWay decides one key: "none" (absent everywhere), "l", "r" or "c" (both changed).
func threeWay(bok, lok, rok, eqLR, eqLB, eqRB bool) string {
	switch {
	case !lok && !rok:
		return "none"
	case lok && rok && eqLR:
		return "l"
	case lok == bok && (!lok || eqLB):
		if !rok {
			return "none" // local unchanged, remote deleted it
		}
		return "r"
	case rok == bok && (!rok || eqRB):
		if !lok {
			return "none"
		}
		return "l"
	}
	return "c"
}

func keysOf[V any](ms ...map[string]V) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range ms {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

func jsonEq(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// ---- prefs ----

func (m *merger) prefs(b, l, r map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range keysOf(b, l, r) {
		bv, bok := b[k]
		lv, lok := l[k]
		rv, rok := r[k]
		switch threeWay(bok, lok, rok, jsonEq(lv, rv), jsonEq(lv, bv), jsonEq(rv, bv)) {
		case "l":
			out[k] = lv
		case "r":
			out[k] = rv
		case "c":
			switch {
			case lok && !rok:
				out[k] = lv
				m.conflict("pref", k, "local", nil)
			case rok && !lok:
				out[k] = rv
				m.conflict("pref", k, "remote", nil)
			default:
				out[k] = lv // both changed: the pushing (later) device wins
				m.conflict("pref", k, "local", rv)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ---- look (icon, picker colours, browser theme: one unit, section 45) ----

// look: a change on one side wins. When both sides changed it differently (typically two copies that had their own
// look before they were synced), the server's (remote) look is kept, so what other computers already show does not
// flip, and the local one is recorded as a "look" conflict: the owner picks the right one in Conflicts.
func (m *merger) look(b, l, r *snapshot.Look) *snapshot.Look {
	if l == nil && r == nil {
		return nil
	}
	if l == nil { // an agent without look support pushed, or nothing could be read: not a removal
		return r.Copy()
	}
	if r == nil {
		return l.Copy()
	}
	switch {
	case l.Same(r):
		return r.Copy()
	case l.Same(b):
		return r.Copy()
	case r.Same(b):
		return l.Copy()
	}
	m.conflict("look", "look", "remote", l)
	return r.Copy()
}

// ---- files ----

func sameFile(a, b snapshot.FileEntry) bool {
	if a.Mode != b.Mode || a.Size != b.Size || len(a.Chunks) != len(b.Chunks) {
		return false
	}
	for i := range a.Chunks {
		if a.Chunks[i] != b.Chunks[i] {
			return false
		}
	}
	return true
}

// laterMTime: two entries with identical content keep the newer mtime (order independent).
func laterMTime(a, b snapshot.FileEntry) snapshot.FileEntry {
	a.MTime = max(a.MTime, b.MTime)
	return a
}

// laterFile picks the winner of two different file entries: later mtime, then (for a stable,
// order-independent result) the larger chunk-id string, then local.
func laterFile(l, r snapshot.FileEntry) (winnerIsLocal bool) {
	if l.MTime != r.MTime {
		return l.MTime > r.MTime
	}
	ls, rs := strings.Join(l.Chunks, ","), strings.Join(r.Chunks, ",")
	if ls != rs {
		return ls > rs
	}
	return true
}

func (m *merger) files(b, l, r map[string]snapshot.FileEntry) (map[string]snapshot.FileEntry, error) {
	out := map[string]snapshot.FileEntry{}
	for _, k := range keysOf(b, l, r) {
		bv, bok := b[k]
		lv, lok := l[k]
		rv, rok := r[k]
		switch threeWay(bok, lok, rok, lok && rok && sameFile(lv, rv), lok && bok && sameFile(lv, bv), rok && bok && sameFile(rv, bv)) {
		case "l":
			out[k] = lv
			if rok && sameFile(lv, rv) {
				out[k] = laterMTime(lv, rv)
			}
		case "r":
			out[k] = rv
		case "c":
			e, err := m.fileConflict(k, bv, bok, lv, lok, rv, rok)
			if err != nil {
				return nil, err
			}
			out[k] = e
		}
	}
	return out, nil
}

func (m *merger) fileConflict(k string, bv snapshot.FileEntry, bok bool, lv snapshot.FileEntry, lok bool, rv snapshot.FileEntry, rok bool) (snapshot.FileEntry, error) {
	switch {
	case lok && !rok:
		m.conflict("file", k, "local", nil)
		return lv, nil
	case rok && !lok:
		m.conflict("file", k, "remote", nil)
		return rv, nil
	}
	if k == "places.sqlite" {
		if e, ok := m.history(k, lv, rv); ok {
			return e, nil
		}
	}
	if kj := keyedJSONKind(k); kj != "" {
		if e, ok := m.keyedFile(k, kj, bv, bok, lv, rv); ok {
			return e, nil
		}
	}
	return m.opaque(k, lv, rv), nil
}

func (m *merger) opaque(k string, lv, rv snapshot.FileEntry) snapshot.FileEntry {
	if laterFile(lv, rv) {
		m.conflict("file", k, "local", rv)
		return lv
	}
	m.conflict("file", k, "remote", lv)
	return rv
}

// readFile concatenates a file entry's chunks.
func (m *merger) readFile(e snapshot.FileEntry) ([]byte, error) {
	var buf bytes.Buffer
	for _, c := range e.Chunks {
		b, err := m.o.Store.Get(c)
		if err != nil {
			return nil, err
		}
		buf.Write(b)
	}
	if int64(buf.Len()) != e.Size {
		return nil, fmt.Errorf("size mismatch reading a file entry")
	}
	return buf.Bytes(), nil
}

// putFile content-addresses new file content and returns its entry.
func (m *merger) putFile(content []byte, mode uint32, mtime int64) snapshot.FileEntry {
	e := snapshot.FileEntry{Mode: mode, MTime: mtime, Size: int64(len(content)), Chunks: []string{}}
	for off := 0; off < len(content); off += m.o.MaxChunk {
		end := min(off+m.o.MaxChunk, len(content))
		id := m.o.Store.ID(content[off:end])
		m.newBlob[id] = append([]byte(nil), content[off:end]...)
		e.Chunks = append(e.Chunks, id)
	}
	return e
}
