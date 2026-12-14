package fsutil

import (
	"net/url"
	"runtime"
	"strings"
)

// SQLiteURI returns the SQLite URI filename ("file:..." with the query) for the database at path. A plain
// url.URL{Scheme: "file", Path: path} is wrong on Windows: "C:\Users\..." becomes "file://C:%5CUsers..." and SQLite reads
// "C:" as the authority. SQLite wants forward slashes and a slash before the drive ("file:///C:/Users/...").
func SQLiteURI(path string, q url.Values) string {
	return sqliteURI(path, runtime.GOOS == "windows", q)
}

func sqliteURI(path string, windows bool, q url.Values) string {
	p := path
	if windows {
		p = strings.ReplaceAll(p, `\`, "/")
		if len(p) >= 2 && p[1] == ':' { // drive letter: C:/x -> /C:/x
			p = "/" + p
		}
	}
	u := url.URL{Scheme: "file", Path: p}
	if len(q) > 0 {
		u.RawQuery = q.Encode()
	}
	return u.String()
}
