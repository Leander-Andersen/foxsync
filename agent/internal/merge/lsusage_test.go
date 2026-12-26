package merge

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/snapshot"
)

func rowsDB(t *testing.T, value string, rewritten bool) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "data.sqlite")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	steps := []string{"CREATE TABLE data (k TEXT PRIMARY KEY, v TEXT)", "INSERT INTO data VALUES ('state', '" + value + "')"}
	if rewritten { // other bytes, same rows
		steps = append(steps, "PRAGMA user_version=1", "PRAGMA user_version=0", "VACUUM")
	}
	for _, q := range steps {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The usage number of localStorage is Firefox's own arithmetic and a rewritten database holds no change: neither may turn a
// change on one computer into a conflict, and the data of the side that changed it must be the one that stays.
func TestLocalStorageUsageAndRewritesAreNoChange(t *testing.T) {
	const db, usage = "|ls/data.sqlite", "|ls/usage"
	s := newStore()
	old, rewritten, mine, theirs := rowsDB(t, "old", false), rowsDB(t, "old", true), rowsDB(t, "mine", false), rowsDB(t, "theirs", false)
	if old == rewritten {
		t.Fatal("the rewritten database has the same bytes")
	}
	man := func(d, u string, at int64) *snapshot.Manifest {
		return &snapshot.Manifest{V: 1, Layer: "common", Extensions: map[string]*snapshot.ExtRecord{"x@y": {Storage: map[string]snapshot.FileEntry{db: s.file(d, at), usage: s.file(u, at)}}}}
	}
	for name, c := range map[string]struct {
		l, r        *snapshot.Manifest
		data, usage string
		conflicts   int
	}{
		"rewritten there, usage here":   {man(old, "u-local", 20), man(rewritten, "u0", 30), "", "", 0},
		"changed here, usage there":     {man(mine, "u1", 20), man(old, "u-remote", 30), mine, "u1", 0},
		"changed there, usage here":     {man(old, "u-local", 30), man(theirs, "u2", 20), theirs, "u2", 0},
		"only the usage, on both sides": {man(old, "u-local", 20), man(old, "u-remote", 30), old, "", 0},
		"rows changed on both":          {man(mine, "u1", 20), man(theirs, "u2", 30), theirs, "u2", 1},
	} {
		res := run(t, s, man(old, "u0", 10), c.l, c.r)
		st := res.Manifest.Extensions["x@y"].Storage
		get := func(k string) string { b, _ := s.Get(st[k].Chunks[0]); return string(b) }
		if len(res.Manifest.Conflicts) != c.conflicts {
			t.Errorf("%s: conflicts %+v", name, res.Manifest.Conflicts)
		}
		if c.data != "" && get(db) != c.data {
			t.Errorf("%s: wrong database", name)
		}
		if c.usage != "" && get(usage) != c.usage {
			t.Errorf("%s: usage %q, want %q", name, get(usage), c.usage)
		}
	}
}
