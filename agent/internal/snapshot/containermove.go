package snapshot

// Moving a container's data to another number (DESIGN section 68). Firefox separates cookies and site data by the
// origin attribute userContextId. All numbers move at once, so that 6->7 and 7->8 do not run into each other:
//
//  1. prepare: the changed files are built in <profile>/foxsync-container-move/new, the originals are only read
//  2. journal: from here on the move is finished, whatever happens
//  3. the originals go to .../hold, then the new files take their places; the originals are archived in the backups
//
// The browser must be closed.

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"foxsync/internal/fsutil"
)

// ContainerMoveDir is where a move is built, inside the profile.
const ContainerMoveDir = "foxsync-container-move"

// ContainerMove is one renumbering of a profile.
type ContainerMove struct {
	Profile    string
	Renumber   map[int64]int64 // old -> new, one-to-one over the containers of the profile
	Containers []byte          // the new containers.json
	Archive    string          // folder that gets the files as they were
}

type moveOp struct {
	Rel string `json:"rel"`
	Had bool   `json:"had"` // something is there now: it is moved aside
	New bool   `json:"new"` // a new one takes its place
}

type moveJournal struct {
	Step    int      `json:"step"` // 1: move aside, 2: put in place, 3: archive is complete
	Archive string   `json:"archive"`
	Ops     []moveOp `json:"ops"`
}

// moveStop is for the tests: it is called before every step that changes something and ends the move there.
var moveStop = func(string) error { return nil }

// ContainerMovePending says whether a move was cut off after its journal was written.
func ContainerMovePending(profile string) bool {
	_, err := os.Lstat(filepath.Join(profile, ContainerMoveDir, "journal.json"))
	return err == nil
}

// MoveContainers prepares and runs a move. An error before the journal leaves every file as it was. done is called when
// the files are in place and before the journal goes; it may be called again by FinishContainerMove.
func MoveContainers(c ContainerMove, done func() error) error {
	if ContainerMovePending(c.Profile) {
		return errors.New("an earlier renumbering is not finished")
	}
	dir := filepath.Join(c.Profile, ContainerMoveDir)
	if err := os.RemoveAll(dir); err != nil { // a preparation that was cut off: copies only
		return err
	}
	p := &preparer{profile: c.Profile, dir: filepath.Join(dir, "new"), m: c.Renumber, sources: map[int64]bool{}, targets: map[int64]bool{}, ops: map[string]*moveOp{}}
	for from, to := range c.Renumber {
		if from != to {
			p.sources[from], p.targets[to] = true, true
		}
	}
	err := p.prepare(c.Containers)
	if err == nil {
		err = moveStop("journal")
	}
	j := moveJournal{Step: 1, Archive: c.Archive}
	if err == nil {
		for _, op := range p.ops {
			j.Ops = append(j.Ops, *op)
		}
		slices.SortFunc(j.Ops, func(a, b moveOp) int { return strings.Compare(a.Rel, b.Rel) })
		err = writeJournal(dir, j)
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	return FinishContainerMove(c.Profile, done)
}

func writeJournal(dir string, j moveJournal) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(dir, "journal.json"), b, 0o600)
}

// FinishContainerMove completes a move whose journal exists; without one it only removes left-over preparations.
// Every step can be repeated.
func FinishContainerMove(profile string, done func() error) error {
	dir := filepath.Join(profile, ContainerMoveDir)
	b, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return os.RemoveAll(dir)
	}
	if err != nil {
		return err
	}
	var j moveJournal
	if err := json.Unmarshal(b, &j); err != nil {
		return fmt.Errorf("the journal of a container renumbering is damaged: %w", err)
	}
	for _, op := range j.Ops {
		if !filepath.IsLocal(filepath.FromSlash(op.Rel)) {
			return fmt.Errorf("the journal of a container renumbering names a path outside the profile: %q", op.Rel)
		}
	}
	at := func(sub string, rel string) string { return filepath.Join(dir, sub, filepath.FromSlash(rel)) }
	live := func(rel string) string { return filepath.Join(profile, filepath.FromSlash(rel)) }
	move := func(from, to string) error {
		if err := moveStop("move " + from); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		return os.Rename(from, to)
	}
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	if j.Step == 1 {
		for _, op := range j.Ops {
			if op.Had && !exists(at("hold", op.Rel)) && exists(live(op.Rel)) {
				if err := move(live(op.Rel), at("hold", op.Rel)); err != nil {
					return err
				}
			}
		}
		j.Step = 2
		if err := moveStop("step2"); err != nil {
			return err
		}
		if err := writeJournal(dir, j); err != nil {
			return err
		}
	}
	if j.Step == 2 {
		for i, op := range j.Ops {
			if !op.New || !exists(at("new", op.Rel)) {
				continue
			}
			if exists(live(op.Rel)) { // the browser ran in between and made it again
				if err := move(live(op.Rel), at("hold", "late/"+strconv.Itoa(i))); err != nil {
					return err
				}
			}
			if err := move(at("new", op.Rel), live(op.Rel)); err != nil {
				return err
			}
		}
		if err := moveStop("archive"); err != nil {
			return err
		}
		if err := copyTree(filepath.Join(dir, "hold"), j.Archive, nil, nil); err != nil {
			return fmt.Errorf("keeping the files as they were: %w", err)
		}
		j.Step = 3
		if err := writeJournal(dir, j); err != nil {
			return err
		}
	}
	if done != nil {
		if err := moveStop("done"); err != nil {
			return err
		}
		if err := done(); err != nil {
			return err
		}
	}
	if err := moveStop("remove"); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "journal.json")); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// copyTree copies the folder src (which may be missing) to dst, private to this user. skip leaves entries out; link
// says which files are not going to be changed and may be hard links.
func copyTree(src, dst string, skip func(rel string) bool, link func(rel string) bool) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == src && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel != "." && skip != nil && skip(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		to := filepath.Join(dst, filepath.FromSlash(rel))
		switch {
		case d.IsDir():
			return os.MkdirAll(to, 0o700)
		case !d.Type().IsRegular():
			return fmt.Errorf("%s is not a plain file", p)
		}
		if link != nil && link(rel) && os.Link(p, to) == nil {
			return nil
		}
		return copyPrivate(p, to)
	})
}

func copyPrivate(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// ---- preparing ----

type preparer struct {
	profile, dir     string
	m                map[int64]int64
	sources, targets map[int64]bool
	ops              map[string]*moveOp
}

func (p *preparer) op(rel string) *moveOp {
	o := p.ops[rel]
	if o == nil {
		_, err := os.Lstat(filepath.Join(p.profile, filepath.FromSlash(rel)))
		o = &moveOp{Rel: rel, Had: err == nil}
		p.ops[rel] = o
	}
	return o
}

func (p *preparer) staged(rel string) string { return filepath.Join(p.dir, filepath.FromSlash(rel)) }

var userContextRE = regexp.MustCompile(`^userContextId=([0-9]+)$`)

// attrs renumbers the origin attributes at the end of an origin, a folder name or a bare suffix ("...^a=1&userContextId=6").
// drop: they name a number that is only a target, so this is left over from a container that is gone and gives way.
func (p *preparer) attrs(s string) (out string, changed, drop bool) {
	i := strings.LastIndexByte(s, '^')
	if i < 0 {
		return s, false, false
	}
	parts := strings.Split(s[i+1:], "&")
	for k, part := range parts {
		m := userContextRE.FindStringSubmatch(part)
		if m == nil {
			continue
		}
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			continue
		}
		if p.sources[n] {
			parts[k], changed = "userContextId="+strconv.FormatInt(p.m[n], 10), true
		} else if p.targets[n] {
			drop = true
		}
	}
	if !changed {
		return s, false, drop
	}
	return s[:i+1] + strings.Join(parts, "&"), true, false
}

func (p *preparer) prepare(containers []byte) error {
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return err
	}
	p.op("containers.json").New = true
	if err := os.WriteFile(p.staged("containers.json"), containers, 0o600); err != nil {
		return err
	}
	for _, f := range []struct {
		rel, table, column string
	}{
		{"cookies.sqlite", "moz_cookies", "originAttributes"},
		{"permissions.sqlite", "moz_perms", "origin"},
		{"webappsstore.sqlite", "webappsstore2", "originAttributes"},
		{"storage/ls-archive.sqlite", "webappsstore2", "originAttributes"},
	} {
		if err := p.database(f.rel, p.staged(f.rel), func(db *sql.DB) (bool, error) { return p.column(db, f.table, f.column) }); err != nil {
			return fmt.Errorf("%s: %w", f.rel, err)
		}
	}
	if err := p.database("places.sqlite", p.staged("places.sqlite"), p.visits); err != nil {
		return fmt.Errorf("places.sqlite: %w", err)
	}
	folders := len(p.ops)
	for _, repo := range []string{"default", "permanent", "temporary", "private"} {
		ents, err := os.ReadDir(filepath.Join(p.profile, "storage", repo))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, de := range ents {
			if !de.IsDir() {
				continue
			}
			name, changed, drop := p.attrs(de.Name())
			rel := "storage/" + repo + "/" + de.Name()
			switch {
			case changed:
				to := "storage/" + repo + "/" + name
				p.op(rel)
				p.op(to).New = true
				if err := p.folder(filepath.Join(p.profile, filepath.FromSlash(rel)), p.staged(to)); err != nil {
					return fmt.Errorf("%s: %w", rel, err)
				}
			case drop:
				p.op(rel)
			}
		}
	}
	folders = len(p.ops) - folders
	// Firefox keeps a list of the folders; marked invalid, it reads them again
	if folders > 0 {
		if err := p.database("storage.sqlite", p.staged("storage.sqlite"), func(db *sql.DB) (bool, error) {
			if ok, err := hasColumn(db, "cache", "valid"); err != nil || !ok {
				return false, err
			}
			_, err := db.Exec(`UPDATE cache SET valid = 0`)
			return true, err
		}); err != nil {
			return fmt.Errorf("storage.sqlite: %w", err)
		}
	}
	if err := p.text("serviceworker.txt", p.serviceWorkers); err != nil {
		return err
	}
	sessions := []string{"sessionstore.jsonlz4"}
	ents, _ := os.ReadDir(filepath.Join(p.profile, "sessionstore-backups"))
	for _, de := range ents {
		if de.Type().IsRegular() && strings.Contains(de.Name(), "lz4") {
			sessions = append(sessions, "sessionstore-backups/"+de.Name())
		}
	}
	for _, rel := range sessions {
		if err := p.text(rel, p.session); err != nil {
			return err
		}
	}
	return nil
}

// database builds the new version of an SQLite file at dst from a copy (with its side files) of the profile's; fn says
// whether it changed anything. Files that are not there are fine, files that cannot be read are not.
func (p *preparer) database(rel, dst string, fn func(*sql.DB) (bool, error)) error {
	src := filepath.Join(p.profile, filepath.FromSlash(rel))
	if fi, err := os.Lstat(src); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if fi.Size() == 0 {
		return nil
	}
	changed, err := rewriteDatabase(src, dst, fn)
	if err != nil {
		return err
	}
	if !changed {
		for _, side := range []string{"", "-wal", "-shm", "-journal"} {
			_ = os.Remove(dst + side)
		}
		return nil
	}
	p.op(rel).New = true
	for _, side := range []string{"-wal", "-shm", "-journal"} {
		if o := p.op(rel + side); !o.Had {
			delete(p.ops, rel+side)
		}
	}
	return nil
}

func rewriteDatabase(src, dst string, fn func(*sql.DB) (bool, error)) (bool, error) {
	if err := copyPrivate(src, dst); err != nil {
		return false, err
	}
	for _, side := range []string{"-wal", "-journal"} {
		if err := copyPrivate(src+side, dst+side); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(dst, nil))
	if err != nil {
		return false, err
	}
	db.SetMaxOpenConns(1)
	changed, err := fn(db)
	if err == nil {
		_, err = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	return changed, err
}

func hasColumn(db *sql.DB, table, column string) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n)
	return n > 0, err
}

// column renumbers the origin attributes in one text column, going by value: no row needs an id.
func (p *preparer) column(db *sql.DB, table, column string) (bool, error) {
	if ok, err := hasColumn(db, table, column); err != nil {
		return false, err
	} else if !ok {
		var tables int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table'`).Scan(&tables); err != nil {
			return false, err
		}
		if tables == 0 {
			return false, nil
		}
		return false, fmt.Errorf("unknown layout: no %s.%s", table, column)
	}
	rows, err := db.Query(fmt.Sprintf(`SELECT DISTINCT %q FROM %q WHERE %q LIKE '%%userContextId=%%'`, column, table, column))
	if err != nil {
		return false, err
	}
	type change struct {
		old, new string
		drop     bool
	}
	var changes []change
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return false, err
		}
		if n, changed, drop := p.attrs(v); changed || drop {
			changes = append(changes, change{v, n, drop})
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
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
	// left-overs go first, then every value steps aside before any takes another's place
	for _, c := range changes {
		if c.drop {
			if _, err := tx.Exec(fmt.Sprintf(`DELETE FROM %q WHERE %q = ?`, table, column), c.old); err != nil {
				return false, err
			}
		}
	}
	for i, c := range changes {
		if !c.drop {
			if _, err := tx.Exec(set, "foxsync-move-"+strconv.Itoa(i), c.old); err != nil {
				return false, err
			}
		}
	}
	for i, c := range changes {
		if !c.drop {
			if _, err := tx.Exec(set, c.new, "foxsync-move-"+strconv.Itoa(i)); err != nil {
				return false, err
			}
		}
	}
	return true, tx.Commit()
}

// visits: places.sqlite notes the container of a visit from schema 88 on. Left-over history stays.
func (p *preparer) visits(db *sql.DB) (bool, error) {
	if ok, err := hasColumn(db, "moz_historyvisits", "userContextId"); err != nil || !ok {
		return false, err
	}
	var n int64
	for from := range p.sources {
		var c int64
		if err := db.QueryRow(`SELECT count(*) FROM moz_historyvisits WHERE userContextId = ?`, from).Scan(&c); err != nil {
			return false, err
		}
		n += c
	}
	if n == 0 {
		return false, nil
	}
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	for from := range p.sources {
		if _, err := tx.Exec(`UPDATE moz_historyvisits SET userContextId = ? WHERE userContextId = ?`, -p.m[from], from); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(`UPDATE moz_historyvisits SET userContextId = -userContextId WHERE userContextId < 0`); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// folder builds the new copy of one origin's storage. The private file system (fs/) is left out: the ids inside are
// hashes of the origin with its number, so the site starts clean there and the original stays in the backup.
func (p *preparer) folder(src, dst string) error {
	isDB := func(rel string) bool {
		base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(rel, "-wal"), "-shm"), "-journal")
		return strings.HasSuffix(base, ".sqlite")
	}
	skip := func(rel string) bool { return rel == "fs" }
	link := func(rel string) bool { return !isDB(rel) && rel != ".metadata-v2" }
	if err := copyTree(src, dst, skip, link); err != nil {
		return err
	}
	meta := filepath.Join(dst, ".metadata-v2")
	if b, err := os.ReadFile(meta); err == nil {
		out, err := p.metadata(b)
		if err != nil {
			return err
		}
		if err := os.WriteFile(meta, out, 0o600); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, f := range []struct{ glob, table, column string }{
		{"idb/*.sqlite", "database", "origin"},
		{"ls/data.sqlite", "database", "origin"},
		{"cache/caches.sqlite", "entries", "response_principal_info"},
	} {
		files, err := filepath.Glob(filepath.Join(globEscape(dst), filepath.FromSlash(f.glob)))
		if err != nil {
			return err
		}
		for _, file := range files {
			db, err := sql.Open("sqlite", fsutil.SQLiteURI(file, nil))
			if err != nil {
				return err
			}
			db.SetMaxOpenConns(1)
			_, err = p.column(db, f.table, f.column)
			if err == nil {
				_, err = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
			}
			if cerr := db.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return fmt.Errorf("%s: %w", filepath.Base(file), err)
			}
		}
	}
	return nil
}

func globEscape(p string) string {
	if filepath.Separator == '\\' {
		return strings.ReplaceAll(p, "[", "[[]")
	}
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(p)
}

// metadata renumbers .metadata-v2: a 17 byte header, then suffix, group and origin, each with its length (big endian),
// then more that stays as it is.
func (p *preparer) metadata(b []byte) ([]byte, error) {
	const header = 17
	unknown := errors.New("unknown layout of .metadata-v2")
	if len(b) < header {
		return nil, unknown
	}
	out := append([]byte{}, b[:header]...)
	rest := b[header:]
	for range 3 {
		if len(rest) < 4 {
			return nil, unknown
		}
		n := int(binary.BigEndian.Uint32(rest))
		if n < 0 || n > len(rest)-4 {
			return nil, unknown
		}
		s, _, _ := p.attrs(string(rest[4 : 4+n]))
		out = binary.BigEndian.AppendUint32(out, uint32(len(s)))
		out = append(out, s...)
		rest = rest[4+n:]
	}
	return append(out, rest...), nil
}

// text rewrites a file of the profile as a whole; fn returning nil: nothing to change.
func (p *preparer) text(rel string, fn func([]byte) ([]byte, error)) error {
	b, err := os.ReadFile(filepath.Join(p.profile, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(b) == 0) {
		return nil
	}
	if err != nil {
		return err
	}
	out, err := fn(b)
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	if out == nil {
		return nil
	}
	p.op(rel).New = true
	if err := os.MkdirAll(filepath.Dir(p.staged(rel)), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p.staged(rel), out, 0o600)
}

// serviceWorkers: serviceworker.txt is a version line and records that end with a line "#"; one line of each record is
// the origin attributes.
func (p *preparer) serviceWorkers(b []byte) ([]byte, error) {
	lines := strings.SplitAfter(string(b), "\n")
	var out, rec []string
	changed, drop := false, false
	for i, l := range lines {
		if i == 0 {
			out = append(out, l)
			continue
		}
		s := strings.TrimRight(l, "\r\n")
		if strings.HasPrefix(s, "^") {
			n, c, d := p.attrs(s)
			changed, drop = changed || c || d, drop || d
			l = n + l[len(s):]
		}
		rec = append(rec, l)
		if s == "#" {
			if !drop {
				out = append(out, rec...)
			}
			rec, drop = nil, false
		}
	}
	if !changed {
		return nil, nil
	}
	return []byte(strings.Join(append(out, rec...), "")), nil
}

// session renumbers the open and closed tabs and the session cookies of a session file.
func (p *preparer) session(b []byte) ([]byte, error) {
	raw, err := mozLz4Decode(b)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	v, changed := p.walk(v)
	if !changed {
		return nil, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return mozLz4Encode(bytes.TrimRight(buf.Bytes(), "\n")), nil
}

var suffixRE = regexp.MustCompile(`\^[A-Za-z0-9%&=._~+-]*userContextId=[0-9]+[A-Za-z0-9%&=._~+-]*`)

func (p *preparer) suffixes(s string) (string, bool) {
	changed := false
	s = suffixRE.ReplaceAllStringFunc(s, func(m string) string {
		n, c, _ := p.attrs(m)
		changed = changed || c
		return n
	})
	return s, changed
}

func (p *preparer) walk(v any) (any, bool) {
	changed := false
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if n, ok := child.(json.Number); ok && k == "userContextId" {
				if id, err := n.Int64(); err == nil && p.sources[id] {
					x[k], changed = json.Number(strconv.FormatInt(p.m[id], 10)), true
				}
				continue
			}
			if s, ok := child.(string); ok && strings.HasSuffix(k, "_base64") {
				if d, err := base64.StdEncoding.DecodeString(s); err == nil {
					if n, c := p.suffixes(string(d)); c {
						x[k], changed = base64.StdEncoding.EncodeToString([]byte(n)), true
						continue
					}
				}
			}
			n, c := p.walk(child)
			x[k], changed = n, changed || c
		}
	case []any:
		for i, child := range x {
			n, c := p.walk(child)
			x[i], changed = n, changed || c
		}
	case string:
		return p.suffixes(x)
	}
	return v, changed
}

// mozLz4: Firefox's "mozLz40\0", the size, then one LZ4 block.
const mozMagic = "mozLz40\x00"

func mozLz4Encode(data []byte) []byte {
	// a single run of literals is a valid block: the session files are small and Firefox writes them again itself
	out := binary.LittleEndian.AppendUint32([]byte(mozMagic), uint32(len(data)))
	n := len(data)
	out = append(out, byte(min(n, 15)<<4))
	if n >= 15 {
		for n -= 15; n >= 255; n -= 255 {
			out = append(out, 255)
		}
		out = append(out, byte(n))
	}
	return append(out, data...)
}

func mozLz4Decode(b []byte) ([]byte, error) {
	bad := errors.New("not a readable mozLz4 file")
	if len(b) < 12 || string(b[:8]) != mozMagic {
		return nil, bad
	}
	size := int(binary.LittleEndian.Uint32(b[8:]))
	if size < 0 || size > 256<<20 {
		return nil, bad
	}
	in, out := b[12:], make([]byte, 0, size)
	length := func(n int) (int, bool) {
		if n != 15 {
			return n, true
		}
		for len(in) > 0 {
			c := int(in[0])
			in = in[1:]
			n += c
			if c != 255 {
				return n, true
			}
		}
		return 0, false
	}
	for len(in) > 0 {
		token := int(in[0])
		in = in[1:]
		lit, ok := length(token >> 4)
		if !ok || lit > len(in) || len(out)+lit > size {
			return nil, bad
		}
		out = append(out, in[:lit]...)
		in = in[lit:]
		if len(in) == 0 {
			break
		}
		if len(in) < 2 {
			return nil, bad
		}
		off := int(binary.LittleEndian.Uint16(in))
		in = in[2:]
		match, ok := length(token & 15)
		match += 4
		if !ok || off == 0 || off > len(out) || len(out)+match > size {
			return nil, bad
		}
		for range match {
			out = append(out, out[len(out)-off])
		}
	}
	if len(out) != size {
		return nil, bad
	}
	return out, nil
}
