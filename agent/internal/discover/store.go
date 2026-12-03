package discover

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/ini"
)

// Writing to the Profile Groups store (DESIGN section 23). Firefox 138+ / Waterfox 6 list profiles in their
// selector from "<root>/Profile Groups/<storeID>.sqlite", table Profiles. A profile created behind the
// browser's back is only visible there once it has a row, so foxsync adds one (and removes it again on
// delete). Writes happen only while no browser of the root runs, always after a timestamped copy of the store.

// StoreOf returns the id of the first Profile Groups store of the root ("" = the root has none).
func StoreOf(root string) string {
	var secs []ini.Section
	if data, err := os.ReadFile(filepath.Join(root, "profiles.ini")); err == nil {
		secs = ini.Parse(data)
	}
	ids := groupStores(root, secs)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// backupStore copies the store (and its -wal when present) next to it as <file>.foxsync-bak-<stamp>.
func backupStore(file, stamp string) (string, error) {
	bak := file + ".foxsync-bak-" + stamp
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	if err := fsutil.WriteFileAtomic(bak, b, 0o600); err != nil {
		return "", err
	}
	if w, err := os.ReadFile(file + "-wal"); err == nil && len(w) > 0 {
		if err := fsutil.WriteFileAtomic(bak+"-wal", w, 0o600); err != nil {
			return "", err
		}
	}
	return bak, nil
}

func openStore(file string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+file+"?_pragma=busy_timeout(3000)")
}

var storeDefaults = map[string]any{
	"avatar": "book", "themeId": "default", "themeFg": "rgb(251,251,254)", "themeBg": "rgb(28,27,34)",
}

// AddToStore inserts a row for the profile directory (stored relative to the root) into the root's group
// store, copying the avatar and theme columns from an existing row. No-op (empty backup) when the root has no
// store or the directory is already a member. Returns the backup path.
func AddToStore(root, name, relPath, stamp string) (string, error) {
	id := StoreOf(root)
	if id == "" {
		return "", nil
	}
	if relPath == "" || filepath.IsAbs(relPath) || strings.Contains(relPath, "..") {
		return "", errors.New("invalid profile path")
	}
	file := storeFile(root, id)
	rows, err := readStore(file)
	if err != nil {
		return "", fmt.Errorf("the Profile Groups store is unreadable, nothing was changed: %w", err)
	}
	for _, r := range rows {
		if resolve(root, r.path, false) == filepath.Clean(filepath.Join(root, relPath)) {
			return "", nil
		}
	}
	bak, err := backupStore(file, stamp)
	if err != nil {
		return "", err
	}
	db, err := openStore(file)
	if err != nil {
		return bak, err
	}
	defer db.Close()
	cols, err := storeColumns(db)
	if err != nil {
		return bak, err
	}
	vals := map[string]any{}
	if len(cols) > 0 {
		// template: the avatar/theme of the first existing row
		sel := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range sel {
			ptrs[i] = &sel[i]
		}
		if err := db.QueryRow("SELECT " + strings.Join(quoteAll(cols), ",") + " FROM Profiles ORDER BY id LIMIT 1").Scan(ptrs...); err == nil {
			for i, c := range cols {
				vals[c] = sel[i]
			}
		}
	}
	for c, d := range storeDefaults {
		if _, ok := vals[c]; !ok {
			vals[c] = d
		}
	}
	vals["path"], vals["name"] = relPath, name
	var names []string
	var args []any
	for _, c := range cols {
		if v, ok := vals[c]; ok {
			names = append(names, `"`+c+`"`)
			args = append(args, v)
		}
	}
	q := fmt.Sprintf("INSERT INTO Profiles (%s) VALUES (%s)", strings.Join(names, ","), strings.TrimSuffix(strings.Repeat("?,", len(names)), ","))
	if _, err := db.Exec(q, args...); err != nil {
		return bak, fmt.Errorf("adding the profile to the Profile Groups store failed (backup %s): %w", bak, err)
	}
	return bak, checkpoint(db)
}

// RemoveFromStore deletes the row of the profile directory from the root's group store (backup first).
func RemoveFromStore(root, dir, stamp string) (string, error) {
	id := StoreOf(root)
	if id == "" {
		return "", nil
	}
	file := storeFile(root, id)
	rows, err := readStore(file)
	if err != nil {
		return "", fmt.Errorf("the Profile Groups store is unreadable, nothing was changed: %w", err)
	}
	var ids []int
	for _, r := range rows {
		if resolve(root, r.path, false) == filepath.Clean(dir) {
			ids = append(ids, r.id)
		}
	}
	if len(ids) == 0 {
		return "", nil
	}
	bak, err := backupStore(file, stamp)
	if err != nil {
		return "", err
	}
	db, err := openStore(file)
	if err != nil {
		return bak, err
	}
	defer db.Close()
	for _, i := range ids {
		if _, err := db.Exec("DELETE FROM Profiles WHERE id = ?", i); err != nil {
			return bak, fmt.Errorf("removing the profile from the Profile Groups store failed (backup %s): %w", bak, err)
		}
	}
	return bak, checkpoint(db)
}

func checkpoint(db *sql.DB) error {
	_, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

func quoteAll(cs []string) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = `"` + c + `"`
	}
	return out
}

func storeColumns(db *sql.DB) ([]string, error) {
	rs, err := db.Query("PRAGMA table_info(Profiles)")
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var cols []string
	for rs.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if err := rs.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		if pk == 0 && regexp.MustCompile(`^[A-Za-z0-9_]+$`).MatchString(name) {
			cols = append(cols, name)
		}
	}
	return cols, rs.Err()
}

// strayNameRE: how browsers name profile folders ("pxmyorot.default-release"; foxsync's own are alike).
var strayNameRE = regexp.MustCompile(`^[a-z0-9]{8}\.[^/]+$`)

var notProfileDirs = map[string]bool{"Profile Groups": true, "Crash Reports": true, "Pending Pings": true, "Background Tasks Profiles": true}

func looksLikeProfile(dir, name string) bool {
	if strayNameRE.MatchString(name) {
		return true
	}
	for _, f := range []string{"prefs.js", "places.sqlite", "compatibility.ini", "times.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return true
		}
	}
	return false
}

// addStrays appends the profile-looking folders of the root that neither profiles.ini nor a store lists.
// They are only reported (Unregistered); nothing is registered automatically.
func addStrays(r Root, ps []Profile) []Profile {
	known := map[string]bool{}
	for _, p := range ps {
		known[filepath.Clean(p.Path)] = true
	}
	ents, err := os.ReadDir(r.Path)
	if err != nil {
		return ps
	}
	for _, e := range ents {
		if !e.IsDir() || notProfileDirs[e.Name()] || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		abs := filepath.Join(r.Path, e.Name())
		if known[abs] || !looksLikeProfile(abs, e.Name()) {
			continue
		}
		p := Profile{Family: r.Family, Root: r.Path, Path: abs, Name: e.Name(), Exists: true, Unregistered: true}
		p.LastVersion, p.LastPlatformDir = readCompat(abs)
		p.Empty = neverUsed(abs)
		ps = append(ps, p)
	}
	return ps
}

// browserProcessFor returns the pid of a running firefox/waterfox process whose command line names the
// root folder (started with -profile <dir inside root> / --profile). Profiles opened without such an
// argument are caught by their lock file instead. 0 = none.
func browserProcessFor(root string) int {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	self := os.Getpid()
	clean := filepath.Clean(root)
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err != nil || len(b) == 0 {
			continue
		}
		args := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
		base := strings.ToLower(filepath.Base(args[0]))
		if !strings.Contains(base, "firefox") && !strings.Contains(base, "waterfox") {
			continue
		}
		for _, a := range args[1:] {
			if a == clean || strings.HasPrefix(a, clean+string(filepath.Separator)) {
				return pid
			}
		}
	}
	return 0
}

const storeIDPref = "toolkit.profiles.storeID"

// neverUsed: the browser never ran on the profile: no places.sqlite and a prefs.js that is missing or holds
// nothing but the group id foxsync itself writes (toolkit.profiles.*).
func neverUsed(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "places.sqlite")); err == nil {
		return false
	}
	b, err := os.ReadFile(filepath.Join(dir, "prefs.js"))
	if err != nil {
		return true
	}
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, `user_pref("toolkit.profiles.`) { // any other line, even a comment, means the browser wrote the file
			continue
		}
		return false
	}
	return true
}

// SetStoreID writes user_pref("toolkit.profiles.storeID", "<id>") into the profile's prefs.js when the root has a
// Profile Groups store: Firefox treats a profile without it as outside the group (no profile menu) even with a row
// in the store. Only that line is added or replaced; prefs.js is created when missing. The pref is policy-excluded
// from sync, so materialising a layer keeps it. onlyMembers: do nothing unless the folder has a row in the store.
func SetStoreID(root, dir string, onlyMembers bool) error {
	id := StoreOf(root)
	if id == "" {
		return nil
	}
	if onlyMembers {
		rows, err := readStore(storeFile(root, id))
		if err != nil {
			return err
		}
		member := false
		for _, r := range rows {
			if resolve(root, r.path, false) == filepath.Clean(dir) {
				member = true
			}
		}
		if !member {
			return nil
		}
	}
	file := filepath.Join(dir, "prefs.js")
	line := fmt.Sprintf("user_pref(%q, %q);", storeIDPref, id)
	data, err := os.ReadFile(file)
	mode := os.FileMode(0o600)
	if err == nil {
		if fi, e := os.Stat(file); e == nil {
			mode = fi.Mode().Perm()
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var out []string
	replaced := false
	for _, l := range strings.SplitAfter(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), `user_pref("`+storeIDPref+`"`) {
			if !replaced {
				out = append(out, line+"\n")
				replaced = true
			}
			continue
		}
		out = append(out, l)
	}
	text := strings.Join(out, "")
	if !replaced {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += line + "\n"
	}
	if text == string(data) {
		return nil
	}
	return fsutil.WriteFileAtomic(file, []byte(text), mode)
}
