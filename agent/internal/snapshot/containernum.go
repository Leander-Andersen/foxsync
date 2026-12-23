package snapshot

// Where a profile holds container numbers (DESIGN section 68). Cookies and site data are never changed: these
// functions only work on staged copies, on snapshot content before it is applied, and they read a profile.

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
)

var userContextRE = regexp.MustCompile(`userContextId=([0-9]+)`)

// SuffixNumbers translates the userContextId of the origin attributes at the end of s ("...^a=1&userContextId=6").
func SuffixNumbers(s string, f func(int64) int64) string {
	i := strings.LastIndexByte(s, '^')
	if i < 0 {
		return s
	}
	parts := strings.Split(s[i+1:], "&")
	for k, part := range parts {
		if v, ok := strings.CutPrefix(part, "userContextId="); ok {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				parts[k] = "userContextId=" + strconv.FormatInt(f(n), 10)
			}
		}
	}
	return s[:i+1] + strings.Join(parts, "&")
}

// HasNumberedFiles says whether the synced file rel can hold container numbers.
func HasNumberedFiles(rel string) bool {
	return rel == "permissions.sqlite" || rel == "places.sqlite"
}

// TranslateFile gives the content of a synced file (rel as HasNumberedFiles, or the path below an add-on's storage
// folder) other container numbers. nil: nothing changes. tmp is a private folder for the work copy.
func TranslateFile(rel string, content []byte, tmp string, f func(int64) int64) ([]byte, error) {
	switch {
	case rel == ".metadata-v2":
		return translateMeta(content, f)
	case rel == "permissions.sqlite":
		return translateDB(content, tmp, func(db *sql.DB) (bool, error) {
			changed, err := translateColumn(db, "moz_perms", "origin", f)
			if ok, cerr := hasColumn(db, "moz_origin_interactions", "origin"); err != nil || cerr != nil || !ok {
				return changed, errors.Join(err, cerr)
			}
			more, err := translateColumn(db, "moz_origin_interactions", "origin", f)
			return changed || more, err
		})
	case rel == "places.sqlite":
		return translateDB(content, tmp, func(db *sql.DB) (bool, error) { return translateVisits(db, f) })
	case strings.HasPrefix(rel, "idb/") && strings.HasSuffix(rel, ".sqlite"), rel == "ls/data.sqlite":
		return translateDB(content, tmp, func(db *sql.DB) (bool, error) { return translateColumn(db, "database", "origin", f) })
	case rel == "cache/caches.sqlite":
		return translateDB(content, tmp, func(db *sql.DB) (bool, error) {
			return translateColumn(db, "entries", "response_principal_info", f)
		})
	}
	return nil, nil
}

func translateDB(content []byte, tmp string, fn func(*sql.DB) (bool, error)) ([]byte, error) {
	if len(content) == 0 {
		return nil, nil
	}
	dir, err := os.MkdirTemp(tmp, "numbers-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	work, out := filepath.Join(dir, "work"), filepath.Join(dir, "out")
	if err := os.WriteFile(work, content, 0o600); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(work, nil))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	changed, err := fn(db)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil || !changed {
		return nil, err
	}
	if err := places.BackupOwn(work, out); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}

func hasColumn(db *sql.DB, table, column string) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n)
	return n > 0, err
}

func columnValues(db *sql.DB, query string) ([]string, error) {
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v sql.NullString
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		if v.Valid {
			out = append(out, v.String)
		}
	}
	return out, rows.Err()
}

// translateColumn translates the origin attributes in one text column, going by value: every value steps aside before
// any takes another's place.
func translateColumn(db *sql.DB, table, column string, f func(int64) int64) (bool, error) {
	if ok, err := hasColumn(db, table, column); err != nil || !ok {
		return false, err
	}
	values, err := columnValues(db, fmt.Sprintf(`SELECT DISTINCT %q FROM %q WHERE %q LIKE '%%userContextId=%%' ORDER BY 1`, column, table, column))
	if err != nil {
		return false, err
	}
	changes := map[string]string{}
	for _, v := range values {
		if n := SuffixNumbers(v, f); n != v {
			changes[v] = n
		}
	}
	if len(changes) == 0 {
		return false, nil
	}
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	set := fmt.Sprintf(`UPDATE %q SET %q = ? WHERE %q = ?`, table, column, column)
	for old := range changes {
		if _, err := tx.Exec(set, "foxsync-number "+old, old); err != nil {
			return false, err
		}
	}
	for old, n := range changes {
		if _, err := tx.Exec(set, n, "foxsync-number "+old); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// translateVisits: places.sqlite notes the container of a visit from schema 88 on.
func translateVisits(db *sql.DB, f func(int64) int64) (bool, error) {
	if ok, err := hasColumn(db, "moz_historyvisits", "userContextId"); err != nil || !ok {
		return false, err
	}
	values, err := columnValues(db, `SELECT DISTINCT userContextId FROM moz_historyvisits WHERE userContextId > 0 ORDER BY userContextId`)
	if err != nil {
		return false, err
	}
	changes := map[int64]int64{}
	for _, v := range values {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && f(n) != n {
			changes[n] = f(n)
		}
	}
	if len(changes) == 0 {
		return false, nil
	}
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	for from, to := range changes {
		if _, err := tx.Exec(`UPDATE moz_historyvisits SET userContextId = ? WHERE userContextId = ?`, -to, from); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(`UPDATE moz_historyvisits SET userContextId = -userContextId WHERE userContextId < 0`); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// translateMeta translates .metadata-v2: a 17 byte header, then suffix, group and origin, each with its length (big
// endian), then more that stays as it is.
func translateMeta(b []byte, f func(int64) int64) ([]byte, error) {
	const header = 17
	if !userContextRE.Match(b) {
		return nil, nil
	}
	unknown := errors.New("unknown layout of .metadata-v2")
	if len(b) < header {
		return nil, unknown
	}
	out := append([]byte{}, b[:header]...)
	rest, changed := b[header:], false
	for range 3 {
		if len(rest) < 4 {
			return nil, unknown
		}
		n := int(binary.BigEndian.Uint32(rest))
		if n < 0 || n > len(rest)-4 {
			return nil, unknown
		}
		old := string(rest[4 : 4+n])
		s := SuffixNumbers(old, f)
		changed = changed || s != old
		out = binary.BigEndian.AppendUint32(out, uint32(len(s)))
		out = append(out, s...)
		rest = rest[4+n:]
	}
	if !changed {
		return nil, nil
	}
	return append(out, rest...), nil
}

// ---- staged copies ----

// Read is the staged content of rel, nil when it is not staged.
func (s *Staged) Read(rel string) ([]byte, error) {
	f := s.Files[rel]
	if f == nil || f.readPath() == "" {
		return nil, nil
	}
	return os.ReadFile(f.readPath())
}

// TranslateNumbers gives the staged copies the synced container numbers: the files of HasNumberedFiles and the add-on
// storage of containers. A file that cannot be translated is left out, so the synced one stays.
func (s *Staged) TranslateNumbers(f func(int64) int64) {
	set := func(sf *StagedFile, name string, content []byte) error {
		p := filepath.Join(s.Dir, "numbered-"+name)
		if err := os.WriteFile(p, content, 0o600); err != nil {
			return err
		}
		sf.StagePath, sf.SrcPath, sf.Size, sf.Reused, sf.Plain, sf.Chunks = p, "", int64(len(content)), false, false, nil
		return nil
	}
	one := func(sf *StagedFile, rel, name string) error {
		if sf == nil || sf.readPath() == "" {
			return nil
		}
		b, err := os.ReadFile(sf.readPath())
		if err != nil {
			return err
		}
		out, err := TranslateFile(rel, b, s.Dir, f)
		if err != nil || out == nil {
			return err
		}
		return set(sf, name, out)
	}
	for _, sf := range s.Files {
		for i := range sf.Timed { // rows that stay on this computer are compared by origin too
			sf.Timed[i].Origin = SuffixNumbers(sf.Timed[i].Origin, f)
		}
	}
	for rel, sf := range s.Files {
		if !HasNumberedFiles(rel) {
			continue
		}
		if err := one(sf, rel, rel); err != nil {
			delete(s.Files, rel)
			s.skip(rel, sf.Target, "its container numbers cannot be read: "+oneLineReason(err))
		}
	}
	n := 0
	for id, x := range s.Exts {
		out := map[string]*StagedFile{}
		for _, key := range slices.Sorted(maps.Keys(x.Storage)) {
			attrs, rel, err := SplitStorageKey(key)
			sf := x.Storage[key]
			if err != nil || !userContextRE.MatchString(attrs) {
				out[key] = sf
				continue
			}
			n++
			if err := one(sf, rel, "ext-"+strconv.Itoa(n)); err != nil {
				s.warn("the storage of add-on %s in a container could not be read: %v", id, oneLineReason(err))
			}
			out[SuffixNumbers(attrs, f)+"|"+rel] = sf
		}
		x.Storage = out
	}
	for rel, r := range s.rec {
		if HasNumberedFiles(rel) || userContextRE.MatchString(rel) {
			r.NoReuse = true
		}
	}
}

// Numbered drops from the index what has to be staged again because its container numbers are translated.
func (idx *FileIndex) Numbered() *FileIndex {
	if idx == nil {
		return nil
	}
	c := *idx
	c.Files = map[string]IndexEntry{}
	for rel, e := range idx.Files {
		if !HasNumberedFiles(rel) && rel != "containers.json" && !userContextRE.MatchString(rel) {
			c.Files[rel] = e
		}
	}
	return &c
}

// ---- reading a profile ----

// NumbersWithData are the container numbers under which the closed profile holds cookies, site data, permissions or
// history. Databases are read from copies in tmp: no file of the profile is opened for writing.
func NumbersWithData(profile, tmp string) map[int64]bool {
	out := map[int64]bool{}
	note := func(s string) {
		for _, m := range userContextRE.FindAllStringSubmatch(s, -1) {
			if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
				out[n] = true
			}
		}
	}
	for _, repo := range []string{"default", "permanent", "temporary", "private"} {
		ents, _ := os.ReadDir(filepath.Join(profile, "storage", repo))
		for _, de := range ents {
			note(de.Name())
		}
	}
	dir, err := os.MkdirTemp(tmp, "data-")
	if err != nil {
		return out
	}
	defer os.RemoveAll(dir)
	for rel, query := range map[string]string{
		"cookies.sqlite":      `SELECT DISTINCT originAttributes FROM moz_cookies`,
		"webappsstore.sqlite": `SELECT DISTINCT originAttributes FROM webappsstore2`,
		"permissions.sqlite":  `SELECT DISTINCT origin FROM moz_perms`,
		"places.sqlite":       `SELECT DISTINCT 'userContextId=' || userContextId FROM moz_historyvisits`,
	} {
		for _, side := range []string{"", "-wal"} {
			if b, err := os.ReadFile(filepath.Join(profile, rel+side)); err == nil {
				_ = os.WriteFile(filepath.Join(dir, rel+side), b, 0o600)
			} else if !errors.Is(err, fs.ErrNotExist) {
				break
			}
		}
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			continue
		}
		db, err := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(dir, rel), nil))
		if err != nil {
			continue
		}
		values, _ := columnValues(db, query)
		_ = db.Close()
		for _, v := range values {
			note(v)
		}
	}
	return out
}

// UsesContainers says whether an enabled add-on of the profile may manage containers. Such an add-on can keep container
// numbers in its own storage, which cannot be translated.
func UsesContainers(profile string) bool {
	b, err := os.ReadFile(filepath.Join(profile, "extensions.json"))
	if err != nil {
		return false
	}
	var doc struct {
		Addons []struct {
			Active      bool `json:"active"`
			Location    string
			Permissions *struct {
				Permissions []string `json:"permissions"`
			} `json:"userPermissions"`
		} `json:"addons"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return false
	}
	for _, a := range doc.Addons {
		if a.Active && a.Location == "app-profile" && a.Permissions != nil {
			for _, p := range a.Permissions.Permissions {
				if p == "contextualIdentities" {
					return true
				}
			}
		}
	}
	return false
}
