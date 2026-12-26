package merge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

const (
	permissionsDB = "permissions.sqlite"
	permDeny      = 2 // nsIPermissionManager.DENY_ACTION
)

// permFile writes a permissions.sqlite entry into dir and returns its path ("" when it cannot be read).
func (m *merger) permFile(dir, name string, e snapshot.FileEntry) string {
	b, err := m.readFile(e)
	p := filepath.Join(dir, name)
	if err != nil || os.WriteFile(p, b, 0o600) != nil {
		return ""
	}
	return p
}

func (m *merger) permDir() (string, bool) {
	if m.o.TmpDir != "" && fsutil.MkdirPrivate(m.o.TmpDir) != nil {
		return "", false
	}
	dir, err := os.MkdirTemp(m.o.TmpDir, "foxsync-perm-")
	return dir, err == nil
}

// canonFor is canonDB, except that permissions.sqlite is compared by its synced permissions only (DESIGN section 73).
func (m *merger) canonFor(path string, e snapshot.FileEntry, ok bool) []byte {
	if path == permissionsDB && ok {
		if dir, made := m.permDir(); made {
			defer os.RemoveAll(dir)
			if p := m.permFile(dir, "a", e); p != "" {
				if rows, known := places.ReadPerms(p); known {
					var out []string
					for k, v := range rows {
						b, _ := json.Marshal([]any{k.Origin, k.Type, v.Permission})
						out = append(out, string(b))
					}
					slices.Sort(out)
					return []byte("permissions\n" + strings.Join(out, "\n"))
				}
			}
		}
	}
	if ok && snapshot.OwnedFile(path) { // compared without the fields the browser owns (DESIGN section 78)
		b, err := m.readFile(e)
		if err != nil {
			return nil
		}
		return snapshot.OwnedCanon(path, b)
	}
	return m.canonDB(e, ok)
}

// permissions merges permissions.sqlite row by row. Only one site permission changed differently on both sides is a
// conflict: the newest change wins (section 50), and a changed permission beats a removed one. ok=false (a schema this
// version does not know, any failure) falls back to the rule for databases.
func (m *merger) permissions(bv snapshot.FileEntry, bok bool, lv, rv snapshot.FileEntry) (snapshot.FileEntry, bool) {
	none := snapshot.FileEntry{}
	dir, made := m.permDir()
	if !made {
		return none, false
	}
	defer os.RemoveAll(dir)
	lp, rp := m.permFile(dir, "l", lv), m.permFile(dir, "r", rv)
	l, ok1 := places.ReadPerms(lp)
	r, ok2 := places.ReadPerms(rp)
	if !ok1 || !ok2 {
		return none, false
	}
	b := map[places.PermKey]places.Perm{}
	if bok {
		if b, ok1 = places.ReadPerms(m.permFile(dir, "b", bv)); !ok1 {
			return none, false
		}
	}
	// a side that lost every row at once is a damaged file, not a person removing them
	for _, side := range []map[places.PermKey]places.Perm{l, r} {
		if places.Restore(side, b, nil) {
			m.notes = append(m.notes, "site permissions: one computer's file held none at all, so it was taken for damaged and the last synced ones are kept")
		}
	}
	// No clock is believed beyond the moment its change can have been made (section 50.4), and the output says so too.
	clamped := false
	clamp := func(side map[places.PermKey]places.Perm, limit func(int64) int64) {
		for k, p := range side {
			if s := p.Modified / 1000; limit(s) < s {
				p.Modified = limit(s) * 1000
				side[k], clamped = p, true
			}
		}
	}
	clamp(l, m.clampL)
	clamp(r, m.clampR)
	keys := map[places.PermKey]bool{}
	for _, side := range []map[places.PermKey]places.Perm{b, l, r} {
		for k := range side {
			keys[k] = true
		}
	}
	type clash struct {
		name      string
		localWins bool
		at        int64
	}
	out := map[places.PermKey]places.Perm{}
	var clashes []clash
	for k := range keys {
		bp, inB := b[k]
		p, inL := l[k]
		q, inR := r[k]
		same := func(x places.Perm, xin bool, y places.Perm, yin bool) bool {
			return xin == yin && x.Permission == y.Permission
		}
		var local bool
		switch {
		case same(p, inL, q, inR), same(p, inL, bp, inB):
			local = false
		case same(q, inR, bp, inB):
			local = true
		default:
			switch {
			case !inL || !inR:
				local = inL // a changed permission beats a removed one
			case (!bok || p.Modified == q.Modified) && (p.Permission == permDeny) != (q.Permission == permDeny):
				local = p.Permission == permDeny // nothing to order them by: the block wins
			default:
				local = p.Modified > q.Modified
			}
			at := p.Modified
			if !local {
				at = q.Modified
			}
			clashes = append(clashes, clash{k.Origin + " " + k.Type, local, at})
		}
		if local && inL {
			out[k] = p
		} else if !local && inR {
			out[k] = q
		}
	}
	slices.SortFunc(clashes, func(a, b clash) int { return strings.Compare(a.name, b.name) })
	equal := func(x map[places.PermKey]places.Perm) bool {
		if len(x) != len(out) {
			return false
		}
		for k, v := range x {
			if w, ok := out[k]; !ok || w.Permission != v.Permission {
				return false
			}
		}
		return true
	}
	var res snapshot.FileEntry
	switch {
	case equal(r) && !clamped:
		res = rv
	case equal(l) && !clamped:
		res = lv
	default:
		if !places.WritePerms(rp, out) || places.Backup(rp, filepath.Join(dir, "o")) != nil {
			return none, false
		}
		content, err := os.ReadFile(filepath.Join(dir, "o"))
		if err != nil {
			return none, false
		}
		res = m.putFile(content, rv.Mode, max(lv.MTime, rv.MTime))
	}
	if len(clashes) > 0 {
		newest := slices.MaxFunc(clashes, func(a, b clash) int { return int(min(max(a.at-b.at, -1), 1)) })
		kept, other := "remote", lv
		if newest.localWins {
			kept, other = "local", rv
		}
		var parts []string
		for _, c := range clashes {
			parts = append(parts, c.name)
		}
		n := len(m.out)
		m.conflictParts("file", permissionsDB, kept, other, 0, 0, parts)
		if len(m.out) > n { // decided by its rows, so it is not the "database changed on both" question
			m.out[n].Rule, m.out[n].Auto = "file", Mode(m.o.Rules, "file") == ModeAuto
		}
	}
	return res, true
}
