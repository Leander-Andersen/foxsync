package snapshot

import (
	"database/sql"
	"fmt"
	"os"
	"strings"

	_ "modernc.org/sqlite"

	"foxsync/internal/fsutil"
	"foxsync/internal/policy"
)

// storage.sync keeps the data of ALL add-ons in one database (DESIGN section 61), so it cannot be left out as a whole:
// a password manager's rows are removed from what is uploaded and the local ones survive a restore.

// sharedExtTables: database (file name at the top of the profile) -> table -> the column naming the owner, and what
// stands before the add-on id in it.
var sharedExtTables = map[string]map[string]struct{ col, prefix string }{
	"storage-sync-v2.sqlite": {"storage_sync_data": {"ext_id", ""}, "storage_sync_mirror": {"ext_id", ""}},
	"storage-sync.sqlite":    {"collection_data": {"collection_name", "default/"}}, // before Firefox 79
}

// IsSharedExtDB says whether rel is a database that holds rows of every add-on.
func IsSharedExtDB(rel string) bool {
	_, ok := sharedExtTables[strings.ToLower(rel)]
	return ok
}

func isSharedExtDB(rel string) bool { return IsSharedExtDB(rel) }

// secretWhere selects the password managers' rows of a table. The ids are constants of this program.
func secretWhere(col, prefix string) string {
	var ids []string
	for _, id := range policy.PasswordManagerIDs() {
		ids = append(ids, "'"+strings.ToLower(prefix+id)+"'")
	}
	return "lower(" + col + ") IN (" + strings.Join(ids, ",") + ")"
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func openOne(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(path, nil))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // ATTACH belongs to one connection
	return db, nil
}

type schemaObj struct{ typ, name, sql string }

func schemaOf(db *sql.DB, schema string) ([]schemaObj, error) {
	rows, err := db.Query("SELECT type, name, sql FROM " + schema + ".sqlite_master WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite~_%' ESCAPE '~' ORDER BY type <> 'table', name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []schemaObj
	for rows.Next() {
		var o schemaObj
		if err := rows.Scan(&o.typ, &o.name, &o.sql); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func columnsOf(db *sql.DB, schema, table string) (map[string]bool, []string, error) {
	rows, err := db.Query("SELECT name FROM pragma_table_info(?, ?)", table, schema)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	set := map[string]bool{}
	var list []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, nil, err
		}
		set[strings.ToLower(n)] = true
		list = append(list, n)
	}
	return set, list, rows.Err()
}

// HasPasswordManagerRows says whether the database at path (any of the shared ones, told apart by its tables) holds rows
// of a password manager.
func HasPasswordManagerRows(path string) (bool, error) {
	db, err := openOne(path)
	if err != nil {
		return false, err
	}
	defer db.Close()
	objs, err := schemaOf(db, "main")
	if err != nil {
		return false, err
	}
	for _, tables := range sharedExtTables {
		for _, o := range objs {
			t, ok := tables[o.name]
			if o.typ != "table" || !ok {
				continue
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM " + quoteIdent(o.name) + " WHERE " + secretWhere(t.col, t.prefix)).Scan(&n); err != nil {
				return false, err
			}
			if n > 0 {
				return true, nil
			}
		}
	}
	return false, nil
}

func secretTable(name string) (col, prefix string, ok bool) {
	for _, tables := range sharedExtTables {
		if t, ok := tables[name]; ok {
			return t.col, t.prefix, true
		}
	}
	return "", "", false
}

// RebuildWithoutPasswordManagers writes dst (which must not exist) with the schema and rows of src minus the password
// managers' rows. It is built row by row in a fixed order rather than copied and trimmed, so equal remaining content
// gives equal bytes (no page leftovers, no change counters of src).
func RebuildWithoutPasswordManagers(src, dst string) error {
	db, err := openOne(dst)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec("ATTACH DATABASE ? AS s", src); err != nil {
		return err
	}
	var userVersion int
	if err := db.QueryRow("PRAGMA s.user_version").Scan(&userVersion); err != nil {
		return err
	}
	objs, err := schemaOf(db, "s")
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, o := range objs { // tables come first, so indexes and triggers are added to filled tables
		if _, err := tx.Exec(o.sql); err != nil {
			return err
		}
		if o.typ != "table" {
			continue
		}
		q := "INSERT INTO main." + quoteIdent(o.name) + " SELECT * FROM s." + quoteIdent(o.name)
		if col, prefix, ok := secretTable(o.name); ok {
			q += " WHERE " + col + " IS NULL OR NOT " + secretWhere(col, prefix)
		}
		if _, err := tx.Exec(q + " ORDER BY 1"); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", userVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

// stripSharedExtDB rewrites a staged copy that holds password manager rows; rebuilt is false (and the copy untouched)
// when it holds none.
func stripSharedExtDB(staged string) (out string, rebuilt bool, err error) {
	has, err := HasPasswordManagerRows(staged)
	if err != nil || !has {
		return staged, false, err
	}
	out = staged + ".clean"
	if err := RebuildWithoutPasswordManagers(staged, out); err != nil {
		return staged, false, err
	}
	_ = os.Remove(staged)
	return out, true, nil
}

// keepSharedExtDB says that a local shared database must not be removed: it holds password manager rows, or that cannot
// be told.
func keepSharedExtDB(path string) bool {
	has, err := HasPasswordManagerRows(path)
	return has || err != nil
}

// writeSharedExtDB replaces dst with the snapshot's database, keeping this computer's password manager rows and taking
// none from the snapshot. When that cannot be done dst stays as it is, with a warning.
func writeSharedExtDB(in ApplyInput, dst, rel string, e FileEntry, res *ApplyResult) error {
	tmp, clean := dst+".foxsync-new", dst+".foxsync-clean"
	remove := func() {
		for _, p := range []string{tmp, clean} {
			for _, side := range []string{"", "-wal", "-shm", "-journal"} {
				_ = os.Remove(p + side)
			}
		}
	}
	remove()
	defer remove()
	if err := writeEntry(in, tmp, rel, e, policy.Result{}); err != nil {
		return err
	}
	inHas, err := HasPasswordManagerRows(tmp)
	if err != nil {
		inHas = false // not a database this program reads: written as it is, unless there is something to keep
	}
	localHas := false
	if _, serr := os.Lstat(dst); serr == nil {
		if localHas, err = HasPasswordManagerRows(dst); err != nil {
			res.Warnings = append(res.Warnings, rel+" not replaced: the local database cannot be read, and it may hold a password manager's data")
			return nil
		}
	}
	if inHas || localHas {
		err := RebuildWithoutPasswordManagers(tmp, clean)
		if err == nil && localHas {
			err = copyPasswordManagerRows(dst, clean)
		}
		if err != nil {
			res.Warnings = append(res.Warnings, rel+" not replaced: this computer's password manager data could not be carried over ("+err.Error()+")")
			return nil
		}
		mt := timeUnix(e.MTime)
		if err := os.Chmod(clean, ClampFileMode(e.Mode)); err != nil {
			return err
		}
		if err := os.Chtimes(clean, mt, mt); err != nil {
			return err
		}
		tmp, clean = clean, tmp
	}
	for _, side := range []string{"-wal", "-shm", "-journal"} {
		_ = os.Remove(dst + side)
	}
	return os.Rename(tmp, dst)
}

// copyPasswordManagerRows copies the password managers' rows of the database from into the database to.
func copyPasswordManagerRows(from, to string) error {
	db, err := openOne(to)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec("ATTACH DATABASE ? AS l", from); err != nil {
		return err
	}
	local, err := schemaOf(db, "l")
	if err != nil {
		return err
	}
	for _, o := range local {
		col, prefix, ok := secretTable(o.name)
		if o.typ != "table" || !ok {
			continue
		}
		have, _, err := columnsOf(db, "main", o.name)
		if err != nil {
			return err
		}
		if len(have) == 0 { // the incoming database is older and lacks the table
			if _, err := db.Exec(o.sql); err != nil {
				return err
			}
			if have, _, err = columnsOf(db, "main", o.name); err != nil {
				return err
			}
		}
		_, cols, err := columnsOf(db, "l", o.name)
		if err != nil {
			return err
		}
		var common []string
		for _, c := range cols {
			if have[strings.ToLower(c)] {
				common = append(common, quoteIdent(c))
			}
		}
		list := strings.Join(common, ",")
		if _, err := db.Exec("INSERT OR REPLACE INTO main." + quoteIdent(o.name) + " (" + list + ") SELECT " + list +
			" FROM l." + quoteIdent(o.name) + " WHERE " + secretWhere(col, prefix)); err != nil {
			return err
		}
	}
	return nil
}

// ComposeSharedDB writes dst (which must not exist): the shared database at content without password manager rows,
// plus the password manager rows of the database at rowsFrom ("" = none).
func ComposeSharedDB(content, rowsFrom, dst string) error {
	if err := RebuildWithoutPasswordManagers(content, dst); err != nil {
		return err
	}
	if rowsFrom == "" {
		return nil
	}
	return copyPasswordManagerRows(rowsFrom, dst)
}
