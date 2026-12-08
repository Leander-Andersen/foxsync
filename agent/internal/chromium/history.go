package chromium

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"

	"foxsync/internal/places"
)

// KnownHistoryVersions is the allowlist of History database versions (meta.version) the union writes to.
//
// Verified: 70 = the History file of Chromium 156.0.8078.114 (Debian build, checked on 2026-12-08 by running the
// browser headless on scratch profiles, merging two profiles' history, restoring it into a third and starting the
// browser on it). Setting FOXSYNC_CHROMIUM_HISTORY_VERSIONS=<n>[,<n>...] extends the list at run time.
var KnownHistoryVersions = map[int]bool{70: true}

func init() {
	for _, f := range strings.Split(os.Getenv("FOXSYNC_CHROMIUM_HISTORY_VERSIONS"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil && n > 0 {
			KnownHistoryVersions[n] = true
		}
	}
}

// ErrUnknownHistory is returned for a History database of a version that is not in KnownHistoryVersions.
var ErrUnknownHistory = errors.New("History database version is not in the known allowlist")

// HistoryStats says what MergeHistory copied.
type HistoryStats struct{ URLs, Visits int }

func dsn(path string, ro bool) string {
	u := url.URL{Scheme: "file", Path: path}
	q := url.Values{}
	if ro {
		q.Set("mode", "ro")
	}
	q.Add("_pragma", "busy_timeout(10000)")
	u.RawQuery = q.Encode()
	return u.String()
}

// HistoryVersion returns meta.version and meta.last_compatible_version of a History database.
func HistoryVersion(path string) (version, compatible int, err error) {
	db, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		return 0, 0, err
	}
	defer db.Close()
	get := func(k string) (int, error) {
		var v string
		if err := db.QueryRow(`SELECT value FROM meta WHERE key = ?`, k).Scan(&v); err != nil {
			return 0, err
		}
		return strconv.Atoi(v)
	}
	if version, err = get("version"); err != nil {
		return 0, 0, fmt.Errorf("History: %w", err)
	}
	compatible, _ = get("last_compatible_version")
	return version, compatible, nil
}

func tableCols(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, table string) map[string]bool {
	out := map[string]bool{}
	rows, err := q.Query(`PRAGMA ` + table[:strings.Index(table, ".")] + `.table_info(` + table[strings.Index(table, ".")+1:] + `)`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil {
			out[name] = true
		}
	}
	return out
}

// MergeHistory writes to out a copy of the winner History database that also holds the visits of the loser: pages
// the winner lacks (matched by address) and visits the winner lacks (matched by page and visit time). Downloads,
// search terms (they point into the Web Data keyword table of one computer), annotations and everything else stay as in
// the winner. Both databases must have the same version and it must be in KnownHistoryVersions, otherwise
// ErrUnknownHistory (or a mismatch error) is returned and the caller falls back to "newest file wins". out must not
// exist; the inputs are only read.
func MergeHistory(winner, loser, out string) (HistoryStats, error) {
	var st HistoryStats
	wv, _, err := HistoryVersion(winner)
	if err != nil {
		return st, err
	}
	lv, _, err := HistoryVersion(loser)
	if err != nil {
		return st, err
	}
	if wv != lv {
		return st, fmt.Errorf("history versions differ (%d vs %d)", wv, lv)
	}
	if !KnownHistoryVersions[wv] {
		return st, fmt.Errorf("%w (version %d)", ErrUnknownHistory, wv)
	}
	if err := places.Backup(winner, out); err != nil {
		return st, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(out)
		}
	}()
	lcopy := filepath.Join(filepath.Dir(out), filepath.Base(out)+".loser")
	_ = os.Remove(lcopy)
	if err := places.Backup(loser, lcopy); err != nil {
		return st, err
	}
	defer os.Remove(lcopy)

	db, err := sql.Open("sqlite", dsn(out, false))
	if err != nil {
		return st, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`ATTACH DATABASE ? AS lo`, lcopy); err != nil {
		return st, err
	}
	tx, err := db.Begin()
	if err != nil {
		return st, err
	}
	defer func() { _ = tx.Rollback() }()

	wu, lu := tableCols(tx, "main.urls"), tableCols(tx, "lo.urls")
	wvs, lvs := tableCols(tx, "main.visits"), tableCols(tx, "lo.visits")
	for _, c := range []string{"id", "url", "title", "visit_count", "typed_count", "last_visit_time", "hidden"} {
		if !wu[c] || !lu[c] {
			return st, fmt.Errorf("history merge: urls lacks %s", c)
		}
	}
	for _, c := range []string{"id", "url", "visit_time"} {
		if !wvs[c] || !lvs[c] {
			return st, fmt.Errorf("history merge: visits lacks %s", c)
		}
	}

	// 1. loser page -> winner page (insert the ones the winner lacks)
	type lurl struct {
		id    int64
		url   string
		title sql.NullString
		vc    int64
		tc    int64
		last  int64
		hid   int64
	}
	var los []lurl
	rows, err := tx.Query(`SELECT id, COALESCE(url,''), title, visit_count, typed_count, last_visit_time, hidden FROM lo.urls`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var u lurl
		if err := rows.Scan(&u.id, &u.url, &u.title, &u.vc, &u.tc, &u.last, &u.hid); err != nil {
			rows.Close()
			return st, err
		}
		los = append(los, u)
	}
	rows.Close()
	idMap := map[int64]int64{}
	newURL := map[int64]bool{}
	for _, u := range los {
		if u.url == "" {
			continue
		}
		var wid int64
		err := tx.QueryRow(`SELECT id FROM main.urls WHERE url = ?`, u.url).Scan(&wid)
		switch {
		case err == nil:
			idMap[u.id] = wid
		case errors.Is(err, sql.ErrNoRows):
			r, err := tx.Exec(`INSERT INTO main.urls (url, title, visit_count, typed_count, last_visit_time, hidden) VALUES (?,?,?,?,?,?)`,
				u.url, u.title, 0, u.tc, u.last, u.hid)
			if err != nil {
				return st, fmt.Errorf("history merge: insert page: %w", err)
			}
			wid, _ = r.LastInsertId()
			idMap[u.id] = wid
			newURL[u.id] = true
			st.URLs++
		default:
			return st, err
		}
	}

	// 2. visits the winner lacks (same page, same time = the same visit)
	copyCols := []string{}
	for _, c := range []string{"visit_time", "external_referrer_url", "transition", "visit_duration", "incremented_omnibox_typed_score", "consider_for_ntp_most_visited", "app_id"} {
		if wvs[c] && lvs[c] {
			copyCols = append(copyCols, c)
		}
	}
	type lvisit struct {
		id, url, from int64
		time          int64
	}
	var lvl []lvisit
	vrows, err := tx.Query(`SELECT id, url, visit_time, COALESCE(from_visit, 0) FROM lo.visits ORDER BY visit_time, id`)
	if err != nil {
		return st, err
	}
	for vrows.Next() {
		var v lvisit
		if err := vrows.Scan(&v.id, &v.url, &v.time, &v.from); err != nil {
			vrows.Close()
			return st, err
		}
		lvl = append(lvl, v)
	}
	vrows.Close()
	visitMap := map[int64]int64{} // loser visit id -> winner visit id
	added := map[int64]int64{}    // winner page id -> visits added
	var inserted []lvisit
	for _, v := range lvl {
		wp, ok := idMap[v.url]
		if !ok {
			continue
		}
		var wid int64
		err := tx.QueryRow(`SELECT id FROM main.visits WHERE url = ? AND visit_time = ?`, wp, v.time).Scan(&wid)
		if err == nil {
			visitMap[v.id] = wid
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return st, err
		}
		cols := "url, " + strings.Join(copyCols, ", ")
		r, err := tx.Exec(`INSERT INTO main.visits (`+cols+`) SELECT ?, `+strings.Join(copyCols, ", ")+` FROM lo.visits WHERE id = ?`, wp, v.id)
		if err != nil {
			return st, fmt.Errorf("history merge: insert visit: %w", err)
		}
		wid, _ = r.LastInsertId()
		visitMap[v.id] = wid
		inserted = append(inserted, v)
		added[wp]++
		st.Visits++
	}
	// 3. the chain of referrers of the inserted visits (when the referring visit is known on the winner's side)
	if wvs["from_visit"] {
		for _, v := range inserted {
			if v.from == 0 {
				continue
			}
			if to, ok := visitMap[v.from]; ok {
				if _, err := tx.Exec(`UPDATE main.visits SET from_visit = ? WHERE id = ?`, to, visitMap[v.id]); err != nil {
					return st, err
				}
			}
		}
	}
	// 4. the pages' counters follow
	for _, u := range los {
		wp, ok := idMap[u.id]
		if !ok {
			continue
		}
		n := added[wp]
		if newURL[u.id] {
			n = added[wp] // a page the winner lacked starts at its visits
		}
		if _, err := tx.Exec(`UPDATE main.urls SET visit_count = visit_count + ?, typed_count = MAX(typed_count, ?), last_visit_time = MAX(last_visit_time, ?),
			title = CASE WHEN COALESCE(title,'') = '' THEN ? ELSE title END WHERE id = ?`, n, u.tc, u.last, u.title, wp); err != nil {
			return st, err
		}
	}
	if err := tx.Commit(); err != nil {
		return st, err
	}
	var chk string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&chk); err != nil || chk != "ok" {
		return st, fmt.Errorf("integrity check failed after the history union (%v %s)", err, chk)
	}
	_, _ = db.Exec(`DETACH DATABASE lo`)
	ok = true
	return st, nil
}
