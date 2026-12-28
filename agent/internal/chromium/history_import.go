package chromium

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

// History from another browser of the family (design 112). The receiver's own History is added to, never replaced:
// only pages and visits, only visits this computer has never had. A visit that was here once and is gone was deleted or
// expired here, so it never comes back; that is what the record of seen visits is for. No vendor table or column is
// touched.

// VisitKey names one visit: its page's address and its time. Time is the visit's time as the browser stores it
// (microseconds since 1601), so that a record can be thinned out by age.
type VisitKey struct {
	Hash uint64
	Time int64
}

func visitKey(url string, t int64) VisitKey {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(t))
	sum := sha256.Sum256(append([]byte(url+"\x00"), b[:]...))
	return VisitKey{binary.LittleEndian.Uint64(sum[:8]), t}
}

// ChromeTime turns Unix seconds into the time of a History database.
func ChromeTime(unix int64) int64 { return (unix + 11644473600) * 1_000_000 }

// The core of a visit's transition, and the flag of the last step of a redirect chain.
const (
	transitionCore      = 0xFF
	transitionTyped     = 1
	transitionAutoSub   = 3
	transitionManualSub = 4
	transitionReload    = 8
	transitionChainEnd  = 0x20000000
)

// History70 says whether the file is a History database of a version foxsync writes to, and why not.
func History70(path string) error {
	v, _, err := HistoryVersion(path)
	if err != nil {
		return err
	}
	if !KnownHistoryVersions[v] {
		return fmt.Errorf("%w (version %d)", ErrUnknownHistory, v)
	}
	return nil
}

// VisitKeys lists every visit of a History database (only read).
func VisitKeys(path string) ([]VisitKey, error) {
	db, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT COALESCE(u.url,''), v.visit_time FROM visits v JOIN urls u ON u.id = v.url`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VisitKey
	for rows.Next() {
		var url string
		var t int64
		if err := rows.Scan(&url, &t); err != nil {
			return nil, err
		}
		out = append(out, visitKey(url, t))
	}
	return out, rows.Err()
}

// ImportHistory adds to dst (a working copy, not a file a browser has open) the visits of src that are newer than since,
// were opened as a page of their own (no frames, reloads or steps of a redirect), have a web address and are not in
// seen. One transaction, checked afterwards. It returns the keys of the added visits.
func ImportHistory(dst, src string, seen map[uint64]bool, since int64) (HistoryStats, []VisitKey, error) {
	var st HistoryStats
	for _, p := range []string{dst, src} {
		if err := History70(p); err != nil {
			return st, nil, err
		}
	}
	db, err := sql.Open("sqlite", dsn(dst, false))
	if err != nil {
		return st, nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`ATTACH DATABASE ? AS src`, src); err != nil {
		return st, nil, err
	}
	tx, err := db.Begin()
	if err != nil {
		return st, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	type visit struct {
		url                        string
		title                      sql.NullString
		time, transition, duration int64
	}
	rows, err := tx.Query(`SELECT u.url, u.title, v.visit_time, v.transition, v.visit_duration
		FROM src.visits v JOIN src.urls u ON u.id = v.url WHERE v.visit_time > ? AND u.hidden = 0 ORDER BY v.visit_time, v.id`, since)
	if err != nil {
		return st, nil, err
	}
	var in []visit
	for rows.Next() {
		var v visit
		if err := rows.Scan(&v.url, &v.title, &v.time, &v.transition, &v.duration); err != nil {
			rows.Close()
			return st, nil, err
		}
		core := v.transition & transitionCore
		low := strings.ToLower(v.url)
		if v.transition&transitionChainEnd == 0 || core == transitionAutoSub || core == transitionManualSub || core == transitionReload ||
			!(strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://")) {
			continue
		}
		in = append(in, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, nil, err
	}

	var added []VisitKey
	for _, v := range in {
		key := visitKey(v.url, v.time)
		if seen[key.Hash] {
			continue
		}
		var id int64
		err := tx.QueryRow(`SELECT id FROM main.urls WHERE url = ?`, v.url).Scan(&id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			r, err := tx.Exec(`INSERT INTO main.urls (url, title, visit_count, typed_count, last_visit_time, hidden) VALUES (?,?,0,0,?,0)`, v.url, v.title, v.time)
			if err != nil {
				return st, nil, fmt.Errorf("history: insert page: %w", err)
			}
			id, _ = r.LastInsertId()
			st.URLs++
		case err != nil:
			return st, nil, err
		default:
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM main.visits WHERE url = ? AND visit_time = ?`, id, v.time).Scan(&n); err != nil {
				return st, nil, err
			}
			if n > 0 {
				continue
			}
		}
		// the referring visit is left empty: it is another database's number
		if _, err := tx.Exec(`INSERT INTO main.visits (url, visit_time, from_visit, transition, visit_duration) VALUES (?,?,0,?,?)`, id, v.time, v.transition, v.duration); err != nil {
			return st, nil, fmt.Errorf("history: insert visit: %w", err)
		}
		typed := 0
		if v.transition&transitionCore == transitionTyped {
			typed = 1
		}
		if _, err := tx.Exec(`UPDATE main.urls SET visit_count = visit_count + 1, typed_count = typed_count + ?, last_visit_time = MAX(last_visit_time, ?),
			title = CASE WHEN COALESCE(title,'') = '' THEN ? ELSE title END WHERE id = ?`, typed, v.time, v.title, id); err != nil {
			return st, nil, err
		}
		added = append(added, key)
		st.Visits++
	}
	if err := tx.Commit(); err != nil {
		return st, nil, err
	}
	var chk string
	if err := db.QueryRow("PRAGMA main.integrity_check").Scan(&chk); err != nil || chk != "ok" {
		return st, nil, fmt.Errorf("integrity check failed after adding history (%v %s)", err, chk)
	}
	_, _ = db.Exec(`DETACH DATABASE src`)
	return st, added, nil
}
