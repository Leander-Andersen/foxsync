package places

import (
	"database/sql"
	"fmt"
)

// Firefox keeps in moz_places.foreign_count how many bookmarks and keywords point at a page. Its triggers for that are
// temporary, they exist only inside a running browser, so whoever writes the file has to count. A page with 0 and no visit
// is an orphan to Firefox: it removes the page, and with it the bookmark, minutes after the start (DESIGN section 82).

const refs = `((SELECT COUNT(*) FROM moz_bookmarks WHERE fk = moz_places.id) + (SELECT COUNT(*) FROM moz_keywords WHERE place_id = moz_places.id))`

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
	Exec(string, ...any) (sql.Result, error)
}

// refsOf is refs without the keywords when the database has no such table; "" when there is
// nothing to count.
func refsOf(q querier) string {
	switch {
	case !tableCols(q, "moz_places")["foreign_count"] || !tableCols(q, "moz_bookmarks")["fk"]:
		return ""
	case !tableCols(q, "moz_keywords")["place_id"]:
		return `(SELECT COUNT(*) FROM moz_bookmarks WHERE fk = moz_places.id)`
	}
	return refs
}

// recount sets foreign_count as Firefox's own maintenance does (PlacesDBUtils, "recalculate foreign_count").
func recount(q querier) (int64, error) {
	want := refsOf(q)
	if want == "" {
		return 0, nil
	}
	pages := `SELECT fk FROM moz_bookmarks WHERE fk IS NOT NULL`
	if want == refs {
		pages += ` UNION SELECT place_id FROM moz_keywords`
	}
	r, err := q.Exec(`UPDATE moz_places SET foreign_count = ` + want + ` WHERE (foreign_count <> 0 OR id IN (` + pages + `)) AND foreign_count <> ` + want)
	if err != nil {
		return 0, fmt.Errorf("count the bookmarks of the pages: %w", err)
	}
	return r.RowsAffected()
}

// RepairCounts corrects a places.sqlite whose pages are counted too low, as versions up to 0.12.0-b.2 left them, and
// says how many pages that were. The browser must be closed. A healthy file is only read.
func RepairCounts(path string) (int64, error) {
	ver, err := UserVersion(path)
	if err != nil || !KnownSchemas[ver] {
		return 0, err
	}
	low, err := countedLow(path)
	if err != nil || low == 0 {
		return 0, err
	}
	db, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		return 0, err
	}
	db.SetMaxOpenConns(1)
	_, err = recount(db)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	return low, nil
}

func countedLow(path string) (n int64, err error) {
	db, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		return 0, err
	}
	defer db.Close()
	want := refsOf(db)
	if want == "" {
		return 0, nil
	}
	// asked from the side of the bookmarks: only a page with one can be counted too low, and a history can hold 500 000 pages
	pages := `SELECT fk FROM moz_bookmarks WHERE fk IS NOT NULL`
	if want == refs {
		pages += ` UNION SELECT place_id FROM moz_keywords`
	}
	err = db.QueryRow(`SELECT COUNT(*) FROM moz_places WHERE id IN (` + pages + `) AND foreign_count < ` + want).Scan(&n)
	return n, err
}
