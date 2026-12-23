package places

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// SameAcrossSchemas says whether two places.sqlite of different known schemas hold the same rows: a browser of the
// other version that only opened the file adds (or leaves unused) the column userContextId, orders the columns of
// moz_origins its own way and writes its user_version. false for equal versions (the bytes are compared then) and when
// it cannot be told.
func SameAcrossSchemas(a, b string) bool {
	va, err1 := UserVersion(a)
	vb, err2 := UserVersion(b)
	if err1 != nil || err2 != nil || va == vb || !KnownSchemas[va] || !KnownSchemas[vb] {
		return false
	}
	x, err1 := rowsByName(a)
	y, err2 := rowsByName(b)
	return err1 == nil && err2 == nil && slices.Equal(x, y)
}

// rowsByName lists a hash of every row of every table with its columns by name, sorted (a history can hold a million rows). A userContextId of 0 (the default) is
// left out, as a database without the column means the same.
func rowsByName(path string) ([][16]byte, error) {
	db, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var tables []string
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		tables = append(tables, n)
	}
	rows.Close()
	var out [][16]byte
	for _, t := range tables {
		r, err := db.Query(`SELECT * FROM "` + strings.ReplaceAll(t, `"`, `""`) + `"`)
		if err != nil {
			return nil, err
		}
		cols, err := r.Columns()
		if err != nil {
			r.Close()
			return nil, err
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for r.Next() {
			if err := r.Scan(ptrs...); err != nil {
				r.Close()
				return nil, err
			}
			var cells []string
			for i, c := range cols {
				if c == "userContextId" && vals[i] == int64(0) {
					continue
				}
				cells = append(cells, fmt.Sprintf("%s=%T:%q", c, vals[i], fmt.Sprint(vals[i])))
			}
			slices.Sort(cells)
			h := sha256.Sum256([]byte(t + " " + strings.Join(cells, " ")))
			out = append(out, [16]byte(h[:16]))
		}
		err = r.Err()
		r.Close()
		if err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b [16]byte) int { return bytes.Compare(a[:], b[:]) })
	return out, nil
}
