// Package places reads bookmarks out of places.sqlite into a normalised, browser-neutral tree
// (keyed by guid) and writes such a tree back row-level, but only for known schema versions.
//
// History stays native in v1: the whole places.sqlite (a VACUUM INTO copy, never a live WAL
// file) is stored in the native layer by the snapshot code. Bookmarks are additionally
// normalised into the common layer by this package.
//
// UNVERIFIED against a live Firefox: url_hash (HashURL) is a best-effort port of Firefox's
// hash, and the KnownSchemas allowlist. Apply works on a temp copy with an integrity check and
// the caller has made a backup tarball; see the report's open questions.
package places

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"foxsync/internal/fsutil"
)

// Bookmark types as stored by Places.
const (
	TypeBookmark  = 1
	TypeFolder    = 2
	TypeSeparator = 3
)

// RootGUIDs are the fixed Places roots. Their rows are never created or deleted.
var RootGUIDs = map[string]bool{
	"root________": true, "menu________": true, "toolbar_____": true,
	"unfiled_____": true, "mobile______": true, "tags________": true,
}

type Node struct {
	Parent   string `json:"parent,omitempty"`
	Type     int    `json:"type"`
	Index    int    `json:"index"`
	Title    string `json:"title,omitempty"`
	URL      string `json:"url,omitempty"`
	Added    int64  `json:"added,omitempty"`
	Modified int64  `json:"modified"`
}

// Tree is the normalised bookmark set. Tombstones (guid -> deletion time) are filled by the
// phase-3 merge engine; phase 2 only carries them through.
type Tree struct {
	Nodes      map[string]Node  `json:"nodes"`
	Tombstones map[string]int64 `json:"tombstones,omitempty"`
}

// KnownSchemas is the allowlist of PRAGMA user_version values that Apply and MergeHistory will
// write to. Only versions verified against a real browser belong here.
//
// Verified: 86 = places.sqlite of Firefox ESR 153.7.0 (checked on 2026-11-29 by importing
// bookmarks into a scratch profile, restoring them into a second one and starting Firefox on it).
// The favicons.sqlite of the same build reports user_version 0 (it is regenerated and never synced).
//
// Verified: 88 = places.sqlite of Firefox 161.0.1 (official Mozilla tarball, checked on 2026-12-06 with
// scripts/e2e-firefox.sh and FOXSYNC_FIREFOX_BIN: bookmark and history merge, restore into a second profile,
// Firefox started on both, no corrupt or recreated places.sqlite). Against 86 it adds
// moz_historyvisits.userContextId (INTEGER NOT NULL DEFAULT 0; copied as is by the history merge, which only uses
// columns both sides have) and reorders the moz_origins UNIQUE (host, prefix).
//
// Verified: 89 = places.sqlite of Firefox 162.0 (official Mozilla tarball, checked on 2026-12-14 with
// scripts/e2e-firefox.sh and FOXSYNC_FIREFOX_BIN, same checks as 88). Its schema (tables, columns, indexes, triggers)
// is identical to 88; only the version stamp moved. Found on Windows, where Firefox 162 kept bookmarks waiting.
var KnownSchemas = map[int]bool{
	86: true,
	88: true,
	89: true,
}

// WaterfoxSchemasVerified: user_version values the lead verified on a real Waterfox
// (6.7.9: 86). Informational; KnownSchemas is what gates writes.
var WaterfoxSchemasVerified = []int{86}

// WaterfoxSchemasUnverified lists places.sqlite user_version values seen (or suspected) on
// Waterfox that have NOT been validated against a real Waterfox. Nothing reads this list for
// decisions: once a version is verified, move it into KnownSchemas. Setting the environment
// variable FOXSYNC_PLACES_SCHEMAS=<n>[,<n>...] extends the allowlist at run time for that
// verification without rebuilding.
var WaterfoxSchemasUnverified = []int{}

func init() {
	for _, f := range strings.Split(os.Getenv("FOXSYNC_PLACES_SCHEMAS"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil && n > 0 {
			KnownSchemas[n] = true
		}
	}
}

var ErrUnknownSchema = errors.New("places.sqlite schema version is not in the known allowlist")

func dsn(path string, ro bool) string { return dsnWait(path, ro, 10*time.Second) }

func dsnWait(path string, ro bool, wait time.Duration) string {
	q := url.Values{}
	if ro {
		q.Set("mode", "ro")
	}
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", wait.Milliseconds()))
	return fsutil.SQLiteURI(path, q)
}

// noFlush: VACUUM INTO flushes its result as the source connection would.
const noFlush = "&_pragma=synchronous(0)"

// Backup makes a consistent copy of a (possibly live, WAL-mode) SQLite DB with VACUUM INTO.
// dst must not exist. The copy is a working file: it is not flushed to the disk (one flush per database was most of the
// time of a sync, DESIGN section 79); whoever puts it in place of a user's file flushes it first.
func Backup(src, dst string) error { return BackupWait(src, dst, 10*time.Second) }

// ErrBusy marks a backup that failed because another connection holds the database locked (a
// running browser keeps some databases in exclusive locking mode). Test with errors.Is.
var ErrBusy = errors.New("database is locked")

// IsBusy says whether err is a SQLite BUSY/LOCKED failure.
func IsBusy(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrBusy) {
		return true
	}
	m := err.Error()
	return strings.Contains(m, "SQLITE_BUSY") || strings.Contains(m, "SQLITE_LOCKED") || strings.Contains(m, "database is locked")
}

// BackupWait is Backup with an explicit busy timeout. A locked database yields an error for which
// IsBusy is true (and errors.Is(err, ErrBusy)); dst is removed on any failure.
func BackupWait(src, dst string, wait time.Duration) (err error) {
	defer func() {
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	db, err := sql.Open("sqlite", dsnWait(src, true, wait)+noFlush)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("VACUUM INTO ?", dst); err != nil {
		if IsBusy(err) {
			return fmt.Errorf("sqlite backup of %s: %w: %v", filepath.Base(src), ErrBusy, err)
		}
		return fmt.Errorf("sqlite backup of %s: %w", filepath.Base(src), err)
	}
	return canonHeader(dst)
}

// canonHeader sets the bookkeeping fields of a freshly vacuumed database file to fixed values: the change counter, the
// schema cookie (VACUUM raises it by one every time), the version-valid-for number, the version of the SQLite library
// that wrote it, and the journal mode mark (browsers choose the mode when they open the file). Two backups of databases that hold the same rows are then the same bytes, so a browser that only opened,
// checkpointed or rewrote a database does not make it look changed. Nobody has dst open, so no cache depends on them.
func canonHeader(dst string) error {
	f, err := os.OpenFile(dst, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	one := []byte{0, 0, 0, 1}
	for _, off := range []int64{24, 40, 92, 96} {
		if _, err := f.WriteAt(one, off); err != nil {
			f.Close()
			return err
		}
	}
	if _, err := f.WriteAt([]byte{1, 1}, 18); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// BackupOwn is Backup of a private copy, which may need its journal replayed first (so it is opened for writing).
func BackupOwn(src, dst string) error {
	db, err := sql.Open("sqlite", dsn(src, false)+noFlush)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("VACUUM INTO ?", dst); err != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("sqlite backup of %s: %w", filepath.Base(src), err)
	}
	return canonHeader(dst)
}

// UserVersion returns PRAGMA user_version.
func UserVersion(path string) (int, error) {
	db, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var v int
	err = db.QueryRow("PRAGMA user_version").Scan(&v)
	return v, err
}

// Extract reads bookmarks and folders (not place: queries) from a places.sqlite copy.
func Extract(path string) (*Tree, error) {
	db, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`
SELECT b.guid, COALESCE(p.guid, ''), b.type, b.position, COALESCE(b.title, ''),
       COALESCE(b.dateAdded, 0), COALESCE(b.lastModified, 0), COALESCE(pl.url, '')
  FROM moz_bookmarks b
  LEFT JOIN moz_bookmarks p ON b.parent = p.id AND b.id != p.id
  LEFT JOIN moz_places pl ON b.fk = pl.id
 ORDER BY b.parent, b.position, b.id`)
	if err != nil {
		return nil, fmt.Errorf("read bookmarks: %w", err)
	}
	defer rows.Close()
	t := &Tree{Nodes: map[string]Node{}}
	next := map[string]int{}
	for rows.Next() {
		var guid string
		var n Node
		if err := rows.Scan(&guid, &n.Parent, &n.Type, &n.Index, &n.Title, &n.Added, &n.Modified, &n.URL); err != nil {
			return nil, err
		}
		if guid == "" {
			continue
		}
		if n.Type == TypeBookmark && (n.URL == "" || strings.HasPrefix(n.URL, "place:")) {
			continue // smart bookmarks / queries are generated per browser
		}
		if guid == "root________" {
			n.Parent = ""
		} else if n.Parent == "" {
			continue // orphan
		}
		n.Index = next[n.Parent] // renumber densely after filtering
		next[n.Parent]++
		t.Nodes[guid] = n
	}
	return t, rows.Err()
}

// Children returns child guids of parent ordered by index.
func (t *Tree) Children(parent string) []string {
	var out []string
	for g, n := range t.Nodes {
		if n.Parent == parent && g != parent {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := t.Nodes[out[i]], t.Nodes[out[j]]
		if a.Index != b.Index {
			return a.Index < b.Index
		}
		return out[i] < out[j]
	})
	return out
}

// Counts returns (bookmarks, folders).
func (t *Tree) Counts() (int, int) {
	var b, f int
	for g, n := range t.Nodes {
		if RootGUIDs[g] {
			continue
		}
		switch n.Type {
		case TypeBookmark:
			b++
		case TypeFolder:
			f++
		}
	}
	return b, f
}

// ValidUUIDGuid says whether g has the shape of a UUID. The node ids of Chromium bookmarks are UUIDs (36 characters: hex and dashes).
func ValidUUIDGuid(g string) bool {
	if len(g) != 36 {
		return false
	}
	for i := 0; i < len(g); i++ {
		c := g[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		case c == '-' && (i == 8 || i == 13 || i == 18 || i == 23):
		default:
			return false
		}
	}
	return true
}

// Validate checks a tree received from a manifest before it is written anywhere.
//
// A tree of the Firefox family has 12-character Places guids only; ValidateChromium is the same check for a Chromium
// bookmark tree, whose nodes have UUIDs (the permanent folders keep the 12-character Places root names).
func (t *Tree) Validate() error { return t.validate(false) }

// ValidateChromium is Validate for a Chromium-family tree: UUID node guids.
func (t *Tree) ValidateChromium() error { return t.validate(true) }

func (t *Tree) validate(chromium bool) error {
	for g, n := range t.Nodes {
		shapeOK := len(g) == 12 && !chromium
		if chromium {
			shapeOK = ValidUUIDGuid(g) || (RootGUIDs[g] && len(g) == 12)
		}
		if !shapeOK || strings.ContainsAny(g, "'\"\\ \x00") {
			return fmt.Errorf("bad bookmark guid %q", g)
		}
		if n.Type < 1 || n.Type > 3 {
			return fmt.Errorf("bad bookmark type for %s", g)
		}
		if g != "root________" {
			if _, ok := t.Nodes[n.Parent]; !ok {
				return fmt.Errorf("bookmark %s has unknown parent", g)
			}
		}
		if n.Type == TypeBookmark && n.URL == "" {
			return fmt.Errorf("bookmark %s has no url", g)
		}
	}
	// cycles
	for g := range t.Nodes {
		seen := map[string]bool{}
		for cur := g; cur != "" && cur != "root________"; cur = t.Nodes[cur].Parent {
			if seen[cur] {
				return fmt.Errorf("bookmark cycle at %s", g)
			}
			seen[cur] = true
		}
	}
	return nil
}

// ApplyResult describes what Apply did.
type ApplyResult struct {
	Inserted, Updated, Deleted int
}

// Apply writes tree into the places.sqlite at path, row-level by guid, replacing the local
// bookmark set (excluding roots and place: queries). It works on a VACUUM INTO copy that is
// integrity-checked and then renamed over the original; the original's -wal/-shm are removed.
// The caller must make sure the browser is not running.
func Apply(path string, t *Tree) (ApplyResult, error) {
	var res ApplyResult
	if err := t.Validate(); err != nil {
		return res, err
	}
	ver, err := UserVersion(path)
	if err != nil {
		return res, err
	}
	if !KnownSchemas[ver] {
		return res, fmt.Errorf("%w (user_version=%d)", ErrUnknownSchema, ver)
	}
	dir := filepath.Dir(path)
	work := filepath.Join(dir, ".foxsync-places-work.sqlite")
	_ = os.Remove(work)
	if err := Backup(path, work); err != nil {
		return res, err
	}
	defer os.Remove(work)
	if fi, err := os.Stat(path); err == nil {
		_ = os.Chmod(work, fi.Mode().Perm())
	}
	db, err := sql.Open("sqlite", dsn(work, false))
	if err != nil {
		return res, err
	}
	registerFuncs()
	db.SetMaxOpenConns(1)
	res, err = applyTx(db, t)
	if err == nil {
		var chk string
		if e := db.QueryRow("PRAGMA integrity_check").Scan(&chk); e != nil || chk != "ok" {
			err = fmt.Errorf("integrity check failed after bookmark apply (%v %s)", e, chk)
		}
	}
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return ApplyResult{}, err
	}
	if err := fsutil.Flush(work); err != nil {
		return ApplyResult{}, err
	}
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")
	if err := os.Rename(work, path); err != nil {
		return ApplyResult{}, err
	}
	return res, nil
}

func applyTx(db *sql.DB, t *Tree) (res ApplyResult, err error) {
	tx, err := db.Begin()
	if err != nil {
		return res, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	type row struct {
		id int64
	}
	ids := map[string]int64{}
	rows, err := tx.Query(`SELECT b.guid, b.id FROM moz_bookmarks b`)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var g string
		var id int64
		if err = rows.Scan(&g, &id); err != nil {
			rows.Close()
			return res, err
		}
		ids[g] = id
	}
	rows.Close()
	// A browser that has only just started may not have made every root folder yet (newer Firefox makes toolbar,
	// unfiled and mobile on demand): add the missing ones as the browser itself would.
	rootTitle := map[string]string{"menu________": "menu", "toolbar_____": "toolbar", "unfiled_____": "unfiled", "mobile______": "mobile", "tags________": "tags"}
	for _, g := range []string{"menu________", "toolbar_____", "unfiled_____", "mobile______", "tags________"} {
		if _, ok := t.Nodes[g]; !ok {
			continue
		}
		if _, ok := ids[g]; ok {
			continue
		}
		rootID, ok := ids["root________"]
		if !ok {
			return res, fmt.Errorf("local places.sqlite lacks root %s", g)
		}
		var pos int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM moz_bookmarks WHERE parent=?`, rootID).Scan(&pos)
		now := time.Now().UnixMicro()
		r, ierr := tx.Exec(`INSERT INTO moz_bookmarks (type, parent, position, title, dateAdded, lastModified, guid) VALUES (2,?,?,?,?,?,?)`,
			rootID, pos, rootTitle[g], now, now, g)
		if ierr != nil {
			return res, fmt.Errorf("add root %s: %w", g, ierr)
		}
		ids[g], _ = r.LastInsertId()
	}

	// Parents before children: breadth-first from the roots.
	order := []string{}
	queue := []string{"root________"}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, c := range t.Children(cur) {
			order = append(order, c)
			queue = append(queue, c)
		}
	}
	keep := map[string]bool{}
	for g := range RootGUIDs {
		keep[g] = true
	}
	for _, g := range order {
		n := t.Nodes[g]
		keep[g] = true
		if RootGUIDs[g] {
			continue // roots exist in every Places database and are never rewritten
		}
		parentID, ok := ids[n.Parent]
		if !ok {
			return res, fmt.Errorf("parent %s of %s missing locally", n.Parent, g)
		}
		var fk any
		if n.Type == TypeBookmark {
			pid, perr := placeID(tx, n.URL)
			if perr != nil {
				return res, perr
			}
			fk = pid
		}
		if id, exists := ids[g]; exists {
			_, err = tx.Exec(`UPDATE moz_bookmarks SET parent=?, position=?, title=?, dateAdded=?, lastModified=?, fk=COALESCE(?, fk) WHERE id=?`,
				parentID, n.Index, nullStr(n.Title), n.Added, n.Modified, fk, id)
			res.Updated++
		} else {
			var r sql.Result
			r, err = tx.Exec(`INSERT INTO moz_bookmarks (type, fk, parent, position, title, dateAdded, lastModified, guid) VALUES (?,?,?,?,?,?,?,?)`,
				n.Type, fk, parentID, n.Index, nullStr(n.Title), n.Added, n.Modified, g)
			if err == nil {
				ids[g], _ = r.LastInsertId()
			}
			res.Inserted++
		}
		if err != nil {
			return res, fmt.Errorf("apply bookmark %s: %w", g, err)
		}
	}
	// Remove local bookmarks the tree does not have (but never roots or place: queries).
	del, err := tx.Query(`SELECT b.guid, b.id FROM moz_bookmarks b LEFT JOIN moz_places pl ON b.fk=pl.id
	  WHERE COALESCE(pl.url,'') NOT LIKE 'place:%'`)
	if err != nil {
		return res, err
	}
	var gone []int64
	for del.Next() {
		var g string
		var id int64
		if err = del.Scan(&g, &id); err != nil {
			del.Close()
			return res, err
		}
		if !keep[g] {
			gone = append(gone, id)
		}
	}
	del.Close()
	for _, id := range gone {
		if _, err = tx.Exec(`DELETE FROM moz_bookmarks WHERE id=?`, id); err != nil {
			return res, err
		}
		res.Deleted++
	}
	if _, err = recount(tx); err != nil {
		return res, err
	}
	err = tx.Commit()
	return res, err
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func placeID(tx *sql.Tx, rawURL string) (int64, error) {
	var id int64
	err := tx.QueryRow(`SELECT id FROM moz_places WHERE url=?`, rawURL).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	origin := originID(tx, rawURL)
	cols := tableCols(tx, "moz_places")
	q := `INSERT INTO moz_places (url, title, rev_host, visit_count, hidden, typed, frecency, guid, url_hash`
	vals := `?, NULL, ?, 0, 0, 0, -1, ?, ?`
	args := []any{rawURL, revHost(rawURL), newGUID(), int64(HashURL(rawURL))}
	if cols["origin_id"] && origin != nil {
		q += ", origin_id"
		vals += ", ?"
		args = append(args, origin)
	}
	if cols["recalc_frecency"] {
		q += ", recalc_frecency"
		vals += ", 1" // ask Firefox to recompute the frecency of this new row
	}
	r, err := tx.Exec(q+") VALUES ("+vals+")", args...)
	if err != nil {
		return 0, fmt.Errorf("insert place: %w", err)
	}
	return r.LastInsertId()
}

// tableCols returns the column names of a table (empty when it does not exist).
func tableCols(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, table string) map[string]bool {
	out := map[string]bool{}
	schema := "main"
	if i := strings.IndexByte(table, '.'); i > 0 {
		schema, table = table[:i], table[i+1:]
	}
	rows, err := q.Query("SELECT name FROM pragma_table_info(?, ?)", table, schema)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			out[n] = true
		}
	}
	return out
}

// originID finds or creates the moz_origins row of a URL (newer schemas keep one per scheme+host
// and moz_places.origin_id points at it). It returns nil when the table is absent or the URL has
// no host; the row is then left without an origin, which Firefox tolerates.
func originID(tx *sql.Tx, rawURL string) any {
	cols := tableCols(tx, "moz_origins")
	if !cols["prefix"] || !cols["host"] {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	prefix := u.Scheme + "://"
	host := strings.ToLower(u.Host)
	var id int64
	if err := tx.QueryRow(`SELECT id FROM moz_origins WHERE prefix=? AND host=?`, prefix, host).Scan(&id); err == nil {
		return id
	}
	r, err := tx.Exec(`INSERT INTO moz_origins (prefix, host, frecency) VALUES (?,?,-1)`, prefix, host)
	if err != nil {
		return nil
	}
	id, _ = r.LastInsertId()
	return id
}

// SeedEmpty writes to dst a places.sqlite with the schema (and Firefox's own bookkeeping tables)
// of src but none of its user data: no history, no places, no non-root bookmarks. The result is a
// valid, empty Places database of the same user_version that bookmarks can then be applied to.
// src must have a known schema. dst must not exist.
func SeedEmpty(src, dst string) error {
	ver, err := UserVersion(src)
	if err != nil {
		return err
	}
	if !KnownSchemas[ver] {
		return fmt.Errorf("%w (user_version=%d)", ErrUnknownSchema, ver)
	}
	if err := Backup(src, dst); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(dst)
		}
	}()
	db, err := sql.Open("sqlite", dsn(dst, false))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	roots := make([]string, 0, len(RootGUIDs))
	for g := range RootGUIDs {
		roots = append(roots, "'"+g+"'")
	}
	for _, q := range []string{
		`DELETE FROM moz_bookmarks WHERE guid NOT IN (` + strings.Join(roots, ",") + `)`,
		`DELETE FROM moz_historyvisits`,
		`DELETE FROM moz_inputhistory`,
		`DELETE FROM moz_keywords`,
		`DELETE FROM moz_places_metadata`,
		`DELETE FROM moz_places_metadata_search_queries`,
		`DELETE FROM moz_places_metadata_snapshots`,
		`DELETE FROM moz_places_metadata_snapshots_extra`,
		`DELETE FROM moz_places_metadata_snapshots_groups`,
		`DELETE FROM moz_places_metadata_groups_to_snapshots`,
		`DELETE FROM moz_places`,
		`DELETE FROM moz_origins`,
		`DELETE FROM moz_bookmarks_deleted`,
		`DELETE FROM moz_annos`,
		`DELETE FROM moz_items_annos`,
	} {
		// tables vary between versions; a missing one is not an error
		if _, err := db.Exec(q); err != nil && !strings.Contains(err.Error(), "no such table") {
			return fmt.Errorf("seed: %w", err)
		}
	}
	// the roots keep their guid/type but must not point at deleted places
	if _, err := db.Exec(`UPDATE moz_bookmarks SET fk = NULL`); err != nil {
		return err
	}
	var chk string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&chk); err != nil || chk != "ok" {
		return fmt.Errorf("seed: integrity check failed (%v %s)", err, chk)
	}
	if _, err := db.Exec(`VACUUM`); err != nil {
		return err
	}
	ok = true
	return nil
}

// Origins of a browser storage database (IndexedDB "idb/*.sqlite", localStorage "ls/data.sqlite"): the table "database"
// names the site or extension that the file belongs to, and the browser refuses the file when that is not its folder's.

// Origin reads it without touching the file or anything next to it. "" when there is none.
func Origin(path string) string {
	for _, extra := range []string{"&immutable=1", ""} { // a fresh database can still have everything in its -wal
		db, err := sql.Open("sqlite", dsn(path, true)+extra)
		if err != nil {
			return ""
		}
		var o sql.NullString
		err = db.QueryRow(`SELECT origin FROM database LIMIT 1`).Scan(&o)
		db.Close()
		if err == nil {
			return o.String
		}
		if _, serr := os.Stat(path + "-wal"); serr != nil {
			return ""
		}
	}
	return ""
}

// SetOrigin replaces old by repl in the origin of a database nobody has open.
func SetOrigin(path, old, repl string) error {
	db, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`UPDATE database SET origin = replace(origin, ?, ?)`, old, repl)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	return err
}

// CanonHeader is what Backup does last; for a staged copy that was changed afterwards.
func CanonHeader(path string) error { return canonHeader(path) }
