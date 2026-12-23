package merge

import (
	"bytes"
	"os"
	"path/filepath"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

// threeWayFile is threeWay for a file entry. Before two differing databases count as changed on both sides, their rows
// are compared: a browser that only opened, checkpointed or rewrote a database changes its bytes without changing what it
// holds, and that is no change to decide about.
func (m *merger) threeWayFile(path string, bv snapshot.FileEntry, bok bool, lv snapshot.FileEntry, lok bool, rv snapshot.FileEntry, rok bool) string {
	eqLR, eqLB, eqRB := lok && rok && sameFile(lv, rv), lok && bok && sameFile(lv, bv), rok && bok && sameFile(rv, bv)
	if lok && rok && snapshot.IsOriginMetaKey(path) {
		return "r" // access times and flags only; every computer keeps its own (DESIGN section 63)
	}
	w := threeWay(bok, lok, rok, eqLR, eqLB, eqRB)
	if w != "c" || path == "places.sqlite" || path == "History" { // those two are merged row by row anyway
		return w
	}
	b, l, r := m.canonFor(path, bv, bok), m.canonFor(path, lv, lok), m.canonFor(path, rv, rok)
	same := func(x, y []byte) bool { return x != nil && bytes.Equal(x, y) }
	if same(l, r) {
		return "r"
	}
	return threeWay(bok, lok, rok, false, same(l, b), same(r, b))
}

// sameDB reports whether two entries are databases holding the same rows.
func (m *merger) sameDB(a, b snapshot.FileEntry) bool {
	x := m.canonDB(a, true)
	return x != nil && bytes.Equal(x, m.canonDB(b, true))
}

// canonDB returns a database in the canonical form of places.Backup: equal rows give equal bytes. nil when the entry is
// not a SQLite database or cannot be read (it then only equals itself byte for byte, the check made before).
func (m *merger) canonDB(e snapshot.FileEntry, ok bool) []byte {
	if !ok || len(e.Chunks) == 0 {
		return nil
	}
	first, err := m.o.Store.Get(e.Chunks[0])
	if err != nil {
		return nil
	}
	value := bytes.HasPrefix(first, []byte("\xff\x06\x00\x00sNaPpY")) // a large IndexedDB value in a file of its own
	if !value && !bytes.HasPrefix(first, []byte("SQLite format 3\x00")) {
		return nil
	}
	raw, err := m.readFile(e)
	if err != nil {
		return nil
	}
	if m.o.TmpDir != "" && fsutil.MkdirPrivate(m.o.TmpDir) != nil {
		return nil
	}
	dir, err := os.MkdirTemp(m.o.TmpDir, "foxsync-db-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	src, dst := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if os.WriteFile(src, raw, 0o600) != nil {
		return nil
	}
	if value { // compared in the older form (DESIGN section 77)
		if _, err := snapshot.OlderValueFile(src); err != nil {
			return nil
		}
		dst = src
	} else {
		if places.Backup(src, dst) != nil || snapshot.NeutraliseOrigin(dst) != nil {
			return nil // (older agents stored the UUID of the computer that wrote it)
		}
		if _, _, err := snapshot.OlderIDB(dst, nil); err != nil {
			return nil
		}
	}
	out, err := os.ReadFile(dst)
	if err != nil {
		return nil
	}
	return out
}
