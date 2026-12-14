package discover

import (
	"database/sql"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	_ "modernc.org/sqlite"

	"foxsync/internal/fsutil"
	"foxsync/internal/ini"
)

// Profile groups ("selectable profiles", Firefox 138+ / Waterfox 6) keep their member list in
// "<root>/Profile Groups/<storeID>.sqlite", table Profiles (id, path, name, ...). Members are also
// listed in profiles.ini only when they were created by the classic manager, so the store is the
// authority for membership and for the display name. Only the columns id, path and name are used.

var storeIDRe = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)

// groupStores lists the store ids of a root: every StoreID in profiles.ini plus every
// "Profile Groups/*.sqlite" file on disk. A store id with no file is dropped.
func groupStores(root string, secs []ini.Section) []string {
	set := map[string]bool{}
	for _, s := range secs {
		if id := s.Keys["StoreID"]; id != "" && id != "0" && storeIDRe.MatchString(id) {
			set[id] = true
		}
	}
	// StoreID lives on the launcher's [ProfileN] section (not in [General]); a member's prefs.js carries it too
	for _, s := range secs {
		if strings.HasPrefix(s.Name, "Profile") && s.Keys["Path"] != "" {
			if id := prefStoreID(resolve(root, s.Keys["Path"], s.Keys["IsRelative"] == "1")); id != "" {
				set[id] = true
			}
		}
	}
	if ents, err := os.ReadDir(filepath.Join(root, "Profile Groups")); err == nil {
		for _, e := range ents {
			if id, ok := strings.CutSuffix(e.Name(), ".sqlite"); ok && storeIDRe.MatchString(id) && e.Type().IsRegular() {
				set[id] = true
			}
		}
	}
	var ids []string
	for id := range set {
		if _, err := os.Stat(storeFile(root, id)); err == nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

var storeIDPrefRE = regexp.MustCompile(`user_pref\("toolkit\.profiles\.storeID",\s*"([A-Za-z0-9]{1,32})"\)`)

// prefStoreID reads toolkit.profiles.storeID from a profile's prefs.js ("" = none).
func prefStoreID(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "prefs.js"))
	if err != nil {
		return ""
	}
	if m := storeIDPrefRE.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

func storeFile(root, id string) string { return filepath.Join(root, "Profile Groups", id+".sqlite") }

type storeRow struct {
	id         int
	path, name string
}

// mergeGroups adds the members of every store to the classic entries. A member whose directory is
// already listed in profiles.ini keeps that entry (default flag, compat info) but takes the
// group's name and group id; others are added when their directory exists.
func mergeGroups(r Root, classic []Profile, stores []string) []Profile {
	byPath := map[string]int{}
	for i, p := range classic {
		byPath[p.Path] = i
	}
	for _, id := range stores {
		rows, err := readStore(storeFile(r.Path, id))
		if err != nil {
			slog.Debug("profile group store unreadable", "store", id, "root", r.Path, "err", err)
			continue
		}
		for _, row := range rows {
			if row.path == "" {
				continue
			}
			abs := resolve(r.Path, row.path, false) // relative to the root unless absolute
			if i, ok := byPath[abs]; ok {
				if row.name != "" {
					classic[i].Name = row.name
				}
				classic[i].Group, classic[i].order = id, row.id
				continue
			}
			fi, err := os.Stat(abs)
			if err != nil || !fi.IsDir() {
				slog.Debug("profile group member has no directory; ignored", "store", id, "path", abs)
				continue
			}
			p := Profile{Family: r.Family, Root: r.Path, Path: abs, Name: row.name, Group: id, order: row.id, Exists: true}
			if p.Name == "" {
				p.Name = filepath.Base(abs)
			}
			p.LastVersion, p.LastPlatformDir = readCompat(abs)
			p.Empty = neverUsed(abs)
			byPath[abs] = len(classic)
			classic = append(classic, p)
		}
	}
	return classic
}

// readStore reads the Profiles table without ever touching the live store. The browser keeps the
// store in WAL mode with a -shm next to it: even a "read-only" SQLite open may create or modify
// -wal/-shm, a checkpoint rewrites the main file, and mode=ro&immutable=1 would ignore a non-empty
// -wal (stale rows). So the store (+ its -wal when non-empty) is copied into a private temp
// directory and the copy is read; the -shm is never copied (SQLite rebuilds it from the -wal).
func readStore(path string) ([]storeRow, error) {
	tmp, err := os.MkdirTemp("", "foxsync-store-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	cp := filepath.Join(tmp, "store.sqlite")
	if err := copyFile(path, cp); err != nil {
		return nil, err
	}
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
		if err := copyFile(path+"-wal", cp+"-wal"); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(cp, url.Values{"_pragma": {"busy_timeout(2000)"}}))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rs, err := db.Query(`SELECT id, path, name FROM Profiles ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []storeRow
	for rs.Next() {
		var r storeRow
		var p, n sql.NullString
		if err := rs.Scan(&r.id, &p, &n); err != nil {
			return nil, err
		}
		r.path, r.name = p.String, n.String
		out = append(out, r)
	}
	return out, rs.Err()
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
