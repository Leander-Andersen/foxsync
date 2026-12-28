package places

import "database/sql"

// HistoryRows counts the history entries of a staged copy of places.sqlite or of a Chromium History file; 0 when it
// cannot be read. For the detailed diagnostics: only the number is used.
func HistoryRows(path string, chromium bool) uint64 {
	db, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		return 0
	}
	defer db.Close()
	q := "SELECT COUNT(*) FROM moz_places WHERE visit_count > 0"
	if chromium {
		q = "SELECT COUNT(*) FROM urls"
	}
	var n uint64
	if db.QueryRow(q).Scan(&n) != nil {
		return 0
	}
	return n
}
