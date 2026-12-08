package places

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// HistoryStats says what MergeHistory copied.
type HistoryStats struct {
	Places, Visits int
}

// MergeHistory writes to out a copy of the winner places.sqlite that additionally holds the
// history rows of the loser: places the winner lacks (matched by guid, then by url) and visits
// the winner lacks (matched by place + visit_date). Bookmarks, keywords and everything else
// come from the winner untouched (bookmarks are merged separately, per guid), except that the address bar's input
// history (moz_inputhistory) and keywords (moz_keywords) of the loser are added too.
//
// Both databases must carry the same PRAGMA user_version and it must be in KnownSchemas;
// otherwise ErrUnknownSchema (or a mismatch error) is returned and the caller falls back to
// "later file wins" plus a conflict record. out must not exist. Inputs are only read.
func MergeHistory(winner, loser, out string) (HistoryStats, error) {
	var st HistoryStats
	wv, err := UserVersion(winner)
	if err != nil {
		return st, err
	}
	lv, err := UserVersion(loser)
	if err != nil {
		return st, err
	}
	if wv != lv {
		return st, fmt.Errorf("history schemas differ (%d vs %d)", wv, lv)
	}
	if !KnownSchemas[wv] {
		return st, fmt.Errorf("%w (user_version=%d)", ErrUnknownSchema, wv)
	}
	if err := Backup(winner, out); err != nil {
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
	if err := Backup(loser, lcopy); err != nil {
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

	wp := tableCols(tx, "main.moz_places")
	lp := tableCols(tx, "lo.moz_places")
	wvv := tableCols(tx, "main.moz_historyvisits")
	lvv := tableCols(tx, "lo.moz_historyvisits")
	for _, c := range []string{"id", "url", "guid", "url_hash"} {
		if !wp[c] || !lp[c] {
			return st, fmt.Errorf("history merge: moz_places lacks %s", c)
		}
	}
	for _, c := range []string{"id", "place_id", "visit_date"} {
		if !wvv[c] || !lvv[c] {
			return st, fmt.Errorf("history merge: moz_historyvisits lacks %s", c)
		}
	}

	// 1. map every loser place to a place of the winner, inserting the ones that are missing
	type lplace struct {
		id        int64
		guid, url string
	}
	var los []lplace
	rows, err := tx.Query(`SELECT id, COALESCE(guid,''), COALESCE(url,'') FROM lo.moz_places WHERE visit_count > 0 OR EXISTS (SELECT 1 FROM lo.moz_historyvisits v WHERE v.place_id = lo.moz_places.id)`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var p lplace
		if err := rows.Scan(&p.id, &p.guid, &p.url); err != nil {
			rows.Close()
			return st, err
		}
		los = append(los, p)
	}
	rows.Close()
	// optional columns copied verbatim when both sides have them
	var copyCols []string
	for _, c := range []string{"title", "rev_host", "hidden", "typed", "description", "preview_image_url", "site_name"} {
		if wp[c] && lp[c] {
			copyCols = append(copyCols, c)
		}
	}
	idMap := map[int64]int64{}
	for _, p := range los {
		var wid int64
		err := tx.QueryRow(`SELECT id FROM main.moz_places WHERE guid = ?`, p.guid).Scan(&wid)
		if errors.Is(err, sql.ErrNoRows) && p.url != "" {
			err = tx.QueryRow(`SELECT id FROM main.moz_places WHERE url_hash = (SELECT url_hash FROM lo.moz_places WHERE id=?) AND url = ?`, p.id, p.url).Scan(&wid)
		}
		if err == nil {
			idMap[p.id] = wid
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return st, err
		}
		cols := "url, guid, url_hash, visit_count, last_visit_date, frecency, foreign_count"
		sel := "url, guid, url_hash, 0, NULL, -1, 0"
		for _, c := range copyCols {
			cols += ", " + c
			sel += ", " + c
		}
		if wp["recalc_frecency"] {
			cols += ", recalc_frecency"
			sel += ", 1"
		}
		if _, err := tx.Exec(`INSERT INTO main.moz_places (`+cols+`) SELECT `+sel+` FROM lo.moz_places WHERE id = ?`, p.id); err != nil {
			return st, fmt.Errorf("history merge: insert place: %w", err)
		}
		if err := tx.QueryRow(`SELECT id FROM main.moz_places WHERE guid = ?`, p.guid).Scan(&wid); err != nil {
			return st, err
		}
		if wp["origin_id"] {
			var u string
			_ = tx.QueryRow(`SELECT url FROM main.moz_places WHERE id=?`, wid).Scan(&u)
			if o := originID(tx, u); o != nil {
				_, _ = tx.Exec(`UPDATE main.moz_places SET origin_id=? WHERE id=?`, o, wid)
			}
		}
		idMap[p.id] = wid
		st.Places++
	}

	// 2. visits
	vcols := []string{"visit_date"}
	for _, c := range []string{"visit_type", "session", "source"} {
		if wvv[c] && lvv[c] {
			vcols = append(vcols, c)
		}
	}
	colList := "place_id"
	sel := "?"
	for _, c := range vcols {
		colList += ", " + c
		sel += ", " + c
	}
	vr, err := tx.Query(`SELECT id, place_id FROM lo.moz_historyvisits`)
	if err != nil {
		return st, err
	}
	type lv2 struct{ id, place int64 }
	var lvs []lv2
	for vr.Next() {
		var v lv2
		if err := vr.Scan(&v.id, &v.place); err != nil {
			vr.Close()
			return st, err
		}
		lvs = append(lvs, v)
	}
	vr.Close()
	touched := map[int64]bool{}
	for _, v := range lvs {
		wid, ok := idMap[v.place]
		if !ok {
			continue
		}
		var dup int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM main.moz_historyvisits w WHERE w.place_id = ? AND w.visit_date = (SELECT visit_date FROM lo.moz_historyvisits WHERE id = ?)`, wid, v.id).Scan(&dup); err != nil {
			return st, err
		}
		if dup > 0 {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO main.moz_historyvisits (`+colList+`) SELECT `+sel+` FROM lo.moz_historyvisits WHERE id = ?`, wid, v.id); err != nil {
			return st, fmt.Errorf("history merge: insert visit: %w", err)
		}
		touched[wid] = true
		st.Visits++
	}
	for wid := range touched {
		if _, err := tx.Exec(`UPDATE main.moz_places SET
		  visit_count = (SELECT COUNT(*) FROM main.moz_historyvisits WHERE place_id = ?1),
		  last_visit_date = (SELECT MAX(visit_date) FROM main.moz_historyvisits WHERE place_id = ?1)
		  WHERE id = ?1`, wid); err != nil {
			return st, err
		}
	}

	// 3. what the visits do not carry, so that keeping the loser's whole file is not needed: the address bar's input
	// history and the keywords of the loser. Best effort: a table that is missing or shaped differently is left alone.
	if wi, li := tableCols(tx, "main.moz_inputhistory"), tableCols(tx, "lo.moz_inputhistory"); wi["place_id"] && wi["input"] && li["place_id"] && li["input"] {
		hasUse := wi["use_count"] && li["use_count"]
		q := `SELECT place_id, input FROM lo.moz_inputhistory`
		if hasUse {
			q = `SELECT place_id, input, use_count FROM lo.moz_inputhistory`
		}
		if ir, err := tx.Query(q); err == nil {
			type inp struct {
				place int64
				input string
				use   float64
			}
			var all []inp
			for ir.Next() {
				var x inp
				if hasUse {
					_ = ir.Scan(&x.place, &x.input, &x.use)
				} else {
					_ = ir.Scan(&x.place, &x.input)
				}
				all = append(all, x)
			}
			ir.Close()
			for _, x := range all {
				if wid, ok := idMap[x.place]; ok {
					if hasUse {
						_, _ = tx.Exec(`INSERT OR IGNORE INTO main.moz_inputhistory (place_id, input, use_count) VALUES (?, ?, ?)`, wid, x.input, x.use)
					} else {
						_, _ = tx.Exec(`INSERT OR IGNORE INTO main.moz_inputhistory (place_id, input) VALUES (?, ?)`, wid, x.input)
					}
				}
			}
		}
	}
	if wk, lk := tableCols(tx, "main.moz_keywords"), tableCols(tx, "lo.moz_keywords"); wk["keyword"] && wk["place_id"] && lk["keyword"] && lk["place_id"] {
		if kr, err := tx.Query(`SELECT keyword, place_id FROM lo.moz_keywords`); err == nil {
			type kw struct {
				word  string
				place int64
			}
			var all []kw
			for kr.Next() {
				var x kw
				_ = kr.Scan(&x.word, &x.place)
				all = append(all, x)
			}
			kr.Close()
			for _, x := range all {
				if wid, ok := idMap[x.place]; ok {
					_, _ = tx.Exec(`INSERT OR IGNORE INTO main.moz_keywords (keyword, place_id) VALUES (?, ?)`, x.word, wid)
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return st, err
	}
	if _, err := db.Exec(`DETACH DATABASE lo`); err != nil {
		return st, err
	}
	var chk string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&chk); err != nil || chk != "ok" {
		return st, fmt.Errorf("history merge: integrity check failed (%v %s)", err, chk)
	}
	ok = true
	return st, nil
}
