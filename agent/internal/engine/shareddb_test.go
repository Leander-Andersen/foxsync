package engine

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/policy"
	"foxsync/internal/state"
)

// The databases all add-ons share (storage-sync-v2.sqlite) get no special handling (DESIGN section 61): every scenario
// here gives the same outcome as it does for an agent without the list of add-ons people sign in to (v0.11.0-b.5).

const sharedDB = "storage-sync-v2.sqlite"

// syncDB writes rows into the shared database of a profile and dates the file at, so that "newest wins" is the same in
// every run.
func syncDB(t *testing.T, m state.Mapping, at int64, rows map[string]string) {
	t.Helper()
	p := filepath.Join(m.Path, sharedDB)
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS storage_sync_data (ext_id TEXT NOT NULL PRIMARY KEY, data TEXT, sync_change_counter INTEGER NOT NULL DEFAULT 1)`,
		`PRAGMA user_version = 2`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for id, v := range rows {
		if _, err := db.Exec(`INSERT OR REPLACE INTO storage_sync_data (ext_id, data) VALUES (?, ?)`, id, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, time.Unix(at, 0), time.Unix(at, 0)); err != nil {
		t.Fatal(err)
	}
}

func syncRows(m state.Mapping) string {
	db, err := sql.Open("sqlite", filepath.Join(m.Path, sharedDB))
	if err != nil {
		return err.Error()
	}
	defer db.Close()
	rows, err := db.Query(`SELECT ext_id, data FROM storage_sync_data ORDER BY ext_id`)
	if err != nil {
		return err.Error()
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, v string
		if err := rows.Scan(&id, &v); err != nil {
			return err.Error()
		}
		out = append(out, id+"="+v)
	}
	return strings.Join(out, " ")
}

// sameAsB5 runs a scenario as an agent without the list and then with it: the outcomes must be equal.
func sameAsB5(t *testing.T, scenario func(t *testing.T) string) {
	t.Helper()
	var old, now string
	asOld(func() { t.Run("b5", func(t *testing.T) { old = scenario(t) }) })
	t.Run("new", func(t *testing.T) { now = scenario(t) })
	if old != now {
		t.Errorf("differs from b.5:\n--- b.5\n%s\n--- this agent\n%s", old, now)
	}
}

// outcome is what both computers hold and what is open, after a step.
func outcome(t *testing.T, s *stickRig, step string) string {
	t.Helper()
	cv := s.open(t, s.a)
	var keys []string
	for _, c := range cv {
		keys = append(keys, c.Key)
	}
	return fmt.Sprintf("%s: A{%s} B{%s} open%v\n", step, syncRows(s.ma), syncRows(s.mb), keys)
}

// One computer has a listed add-on's row and the other none; only one of them ever writes another add-on's row.
func TestSharedDBRowsOnOneComputerLikeB5(t *testing.T) {
	sameAsB5(t, func(t *testing.T) string {
		s := newStickRig(t)
		r := &pwRig{t: t, stick: s}
		at := int64(1700000000)
		next := func() int64 { at += 10; return at }
		syncDB(t, s.ma, next(), map[string]string{otherID: "x0"})
		r.sync(s.a, s.ma)
		if _, err := s.b.RestoreProfile(s.ctx, s.mb, RestoreOpts{}); err != nil {
			t.Fatal(err)
		}
		syncDB(t, s.mb, next(), map[string]string{pwID: "B-row"})
		r.sync(s.b, s.mb)
		r.sync(s.a, s.ma)
		out := outcome(t, s, "start")
		for i := 1; i <= 3; i++ {
			syncDB(t, s.ma, next(), map[string]string{otherID: fmt.Sprintf("x%d", i)})
			r.sync(s.a, s.ma)
			r.sync(s.b, s.mb)
			wrPW(t, s.mb.Path, "native0.dat", fmt.Sprintf("n%d", i))
			r.sync(s.b, s.mb)
			syncDB(t, s.ma, next(), map[string]string{otherID: fmt.Sprintf("y%d", i)})
			r.sync(s.a, s.ma)
			r.sync(s.b, s.mb)
			r.sync(s.a, s.ma)
			out += outcome(t, s, fmt.Sprintf("round %d", i))
		}
		return out
	})
}

// The computer that commits knows more add-ons than the one that reads: nothing of the reader's is removed.
func TestSharedDBLongerListLikeB5(t *testing.T) {
	sameAsB5(t, func(t *testing.T) string {
		s := newStickRig(t)
		r := &pwRig{t: t, stick: s}
		const auth = "authenticator@mymindstorm"
		asB := func(fn func()) {
			if len(policy.PasswordManagerIDs()) == 0 { // the b.5 run
				fn()
				return
			}
			defer policy.SetPasswordManagersForTest([]string{pwID})()
			fn()
		}
		syncDB(t, s.ma, 1700000000, map[string]string{otherID: "x0"})
		r.sync(s.a, s.ma)
		if _, err := s.b.RestoreProfile(s.ctx, s.mb, RestoreOpts{}); err != nil {
			t.Fatal(err)
		}
		syncDB(t, s.mb, 1700000010, map[string]string{auth: "CODES-B"})
		asB(func() { r.sync(s.b, s.mb) })
		r.sync(s.a, s.ma)
		syncDB(t, s.ma, 1700000020, map[string]string{otherID: "x1"})
		r.sync(s.a, s.ma)
		asB(func() { r.sync(s.b, s.mb) })
		return outcome(t, s, "after A's commit")
	})
}

// A damaged (zero-filled) local database does not block the sync.
func TestSharedDBDamagedLocalFileLikeB5(t *testing.T) {
	sameAsB5(t, func(t *testing.T) string {
		s := newStickRig(t)
		r := &pwRig{t: t, stick: s}
		syncDB(t, s.ma, 1700000000, map[string]string{otherID: "x0", pwID: "A-row"})
		asOld(func() { r.sync(s.a, s.ma) })
		if _, err := s.b.RestoreProfile(s.ctx, s.mb, RestoreOpts{}); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(s.mb.Path, sharedDB)
		if err := os.WriteFile(p, make([]byte, 4096), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, time.Unix(1700000020, 0), time.Unix(1700000020, 0))
		setPWPref(t, s.mb, "b1")
		out := s.b.SyncProfile(s.ctx, s.mb)
		a := s.a.SyncProfile(s.ctx, s.ma)
		st, err := os.Stat(filepath.Join(s.ma.Path, sharedDB))
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("B err=%v; A err=%v, A's database %d bytes, rows %s", out.Err != nil, a.Err != nil, st.Size(), syncRows(s.ma))
	})
}
