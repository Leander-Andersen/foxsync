package places

import (
	"database/sql"
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
)

// permissions.sqlite (DESIGN section 73). Every computer keeps rows that are only its own: what its add-ons were given
// under their ids of this profile (moz-extension://<uuid>), and permissions that end with the session or at a time.
// Those are neither compared nor synced; the rest is compared row by row (origin and type). The origin is taken whole,
// with its ^userContextId suffix.

const ownPerm = `(origin LIKE 'moz-extension://%' OR expireType != 0)`

// PermKey names one site permission.
type PermKey struct{ Origin, Type string }

// Perm is what a site permission says, and when it was last set.
type Perm struct {
	Permission int64
	Modified   int64
}

func openPerms(path string, ro bool) (*sql.DB, bool) {
	db, err := sql.Open("sqlite", dsn(path, ro))
	if err != nil {
		return nil, false
	}
	db.SetMaxOpenConns(1)
	var v, cols int
	// schema 12 and 13 have the same moz_perms; anything else is left alone
	if db.QueryRow(`PRAGMA user_version`).Scan(&v) != nil || v < 12 || v > 13 ||
		db.QueryRow(`SELECT count(*) FROM pragma_table_info('moz_perms') WHERE name IN ('origin','type','permission','expireType','expireTime','modificationTime')`).Scan(&cols) != nil || cols != 6 {
		db.Close()
		return nil, false
	}
	return db, true
}

// ReadPerms returns the synced permissions of a permissions.sqlite; false for one this version does not understand.
func ReadPerms(path string) (map[PermKey]Perm, bool) {
	db, ok := openPerms(path, true)
	if !ok {
		return nil, false
	}
	defer db.Close()
	rows, err := db.Query(`SELECT origin, type, permission, ifnull(modificationTime,0) FROM moz_perms WHERE NOT ` + ownPerm + ` ORDER BY modificationTime, id`)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	out := map[PermKey]Perm{}
	for rows.Next() {
		var k PermKey
		var p Perm
		if rows.Scan(&k.Origin, &k.Type, &p.Permission, &p.Modified) != nil {
			return nil, false
		}
		out[k] = p
	}
	return out, rows.Err() == nil
}

// SamePerms says whether two permissions.sqlite files give the same synced permissions; ok is false when one of them
// cannot be compared that way.
func SamePerms(a, b string) (same, ok bool) {
	x, ok1 := ReadPerms(a)
	y, ok2 := ReadPerms(b)
	if !ok1 || !ok2 {
		return false, false
	}
	return EqualPerms(x, y), true
}

// StripOwnPerms removes from a staged copy this computer's own rows and the last visit times (moz_origin_interactions,
// rewritten in use). changed says whether there was anything to remove; timed names the site permissions that have only
// a timed or session row here: Firefox turns the permanent row into that one, so they are not gone.
func StripOwnPerms(path string) (changed bool, timed []PermKey) {
	db, ok := openPerms(path, false)
	if !ok {
		return false, nil
	}
	defer db.Close()
	rows, err := db.Query(`SELECT origin, type FROM moz_perms WHERE expireType != 0 AND origin NOT LIKE 'moz-extension://%'`)
	if err != nil {
		return false, nil
	}
	for rows.Next() {
		var k PermKey
		if rows.Scan(&k.Origin, &k.Type) == nil {
			timed = append(timed, k)
		}
	}
	rows.Close()
	res, err := db.Exec(`DELETE FROM moz_perms WHERE ` + ownPerm)
	if err != nil {
		return false, nil
	}
	n, _ := res.RowsAffected()
	if res, err := db.Exec(`DELETE FROM moz_origin_interactions`); err == nil { // not every version has it
		m, _ := res.RowsAffected()
		n += m
	}
	return n > 0, timed
}

// DamagedRows: with more site permissions than this before, having none at all is a damaged file (Firefox replaces one
// by an empty one), not a person removing them.
const DamagedRows = 3

// Restore gives have the rows of base that are not really gone: all of them when the file looks damaged, else those a
// timed row stands over. damaged says which it was.
func Restore(have, base map[PermKey]Perm, timed []PermKey) (damaged bool) {
	if len(have) == 0 && len(timed) == 0 && len(base) > DamagedRows {
		maps.Copy(have, base)
		return true
	}
	for _, k := range timed {
		if p, ok := base[k]; ok {
			if _, has := have[k]; !has {
				have[k] = p
			}
		}
	}
	return false
}

// EqualPerms says whether two sets of synced permissions say the same.
func EqualPerms(a, b map[PermKey]Perm) bool {
	return maps.EqualFunc(a, b, func(x, y Perm) bool { return x.Permission == y.Permission })
}

const permCols = `origin, type, permission, expireType, expireTime, modificationTime`

// KeepOwnPerms gives next, which is about to replace cur, the rows of cur that are this computer's own, in place of any
// that came with next, and cur's visit times. A timed row does not come back over a permanent one of next: Firefox would
// answer with the timed one, and a block would not work.
func KeepOwnPerms(cur, next string) error {
	db, ok := openPerms(next, false)
	if !ok {
		return nil
	}
	defer db.Close()
	if _, err := os.Stat(cur); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	old, ok := openPerms(cur, true)
	if !ok {
		return errors.New("the file in the profile cannot be read")
	}
	defer old.Close()
	rows, err := old.Query(`SELECT ` + permCols + ` FROM moz_perms WHERE ` + ownPerm)
	if err != nil {
		return err
	}
	defer rows.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM moz_perms WHERE ` + ownPerm); err != nil {
		return err
	}
	for rows.Next() {
		v := make([]any, 6)
		if err := rows.Scan(&v[0], &v[1], &v[2], &v[3], &v[4], &v[5]); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO moz_perms (`+permCols+`) SELECT ?1,?2,?3,?4,?5,?6
			WHERE ?1 LIKE 'moz-extension://%' OR NOT EXISTS (SELECT 1 FROM moz_perms WHERE origin = ?1 AND type = ?2 AND expireType = 0)`, v...); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// the visit times are this computer's own and are in no snapshot
	visits, err := old.Query(`SELECT origin, lastInteractionTime FROM moz_origin_interactions`)
	if err != nil {
		return tx.Commit() // not every version has the table
	}
	defer visits.Close()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS moz_origin_interactions (origin TEXT PRIMARY KEY,lastInteractionTime INTEGER)`); err != nil {
		return err
	}
	for visits.Next() {
		var o, at any
		if err := visits.Scan(&o, &at); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO moz_origin_interactions VALUES (?,?)`, o, at); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// WritePerms makes the synced permissions of a database nobody has open exactly want.
func WritePerms(path string, want map[PermKey]Perm) bool {
	db, ok := openPerms(path, false)
	if !ok {
		return false
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return false
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM moz_perms WHERE NOT ` + ownPerm); err != nil {
		return false
	}
	keys := make([]PermKey, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b PermKey) int {
		return strings.Compare(a.Origin+"\x00"+a.Type, b.Origin+"\x00"+b.Type)
	})
	for _, k := range keys {
		if _, err := tx.Exec(`INSERT INTO moz_perms (`+permCols+`) VALUES (?,?,?,0,0,?)`, k.Origin, k.Type, want[k].Permission, want[k].Modified); err != nil {
			return false
		}
	}
	return tx.Commit() == nil
}
