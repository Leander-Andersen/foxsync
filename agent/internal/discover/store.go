package discover

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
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

// backupStore saves the store next to it as <file>.foxsync-bak-<stamp>. The preferred way is VACUUM INTO: SQLite
// writes one consistent database file, even while the browser has the store open and may checkpoint its -wal at any
// moment (copying the main file and the -wal as two separate reads can pair a checkpointed main file with a stale
// -wal). Only when that fails (a locked or damaged store) the files are copied as before, the main file and its -wal
// when present, and the log line says so.
func backupStore(file, stamp string) (string, error) {
	bak := file + ".foxsync-bak-" + stamp
	verr := vacuumInto(file, bak)
	if verr == nil {
		slog.Info("Profile Groups store backed up", "store", file, "backup", bak, "method", "VACUUM INTO (one consistent file)")
		return bak, nil
	}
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
	slog.Warn("Profile Groups store backed up by copying the files (VACUUM INTO failed)", "store", file, "backup", bak, "err", verr)
	return bak, nil
}

// vacuumInto writes a consistent copy of the database to dst (through a temporary name, so a failure leaves no
// half-written backup).
func vacuumInto(file, dst string) error {
	if _, err := os.Stat(file); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	_ = os.Remove(tmp)
	db, err := openStore(file)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec("VACUUM INTO '" + strings.ReplaceAll(tmp, "'", "''") + "'"); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Remove(dst)
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func openStore(file string) (*sql.DB, error) {
	return sql.Open("sqlite", fsutil.SQLiteURI(file, url.Values{"_pragma": {"busy_timeout(3000)"}}))
}

var storeDefaults = map[string]any{
	"avatar": "book", "themeId": "default", "themeFg": "rgb(251,251,254)", "themeBg": "rgb(28,27,34)",
}

// AddToStore inserts a row for the profile directory (stored relative to the root) into the root's group
// store, copying the avatar and theme columns from an existing row. No-op (empty backup) when the root has no
// store or the directory is already a member. Returns the backup path.
func addToStore(root, name, relPath, stamp string) (string, error) {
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
	if a := unusedAvatar(db); a != "" {
		vals["avatar"] = a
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

// firefoxAvatars: the avatar names Firefox's profile picker knows (an enum, not free text).
var firefoxAvatars = []string{"book", "briefcase", "flower", "heart", "shopping", "star", "circle", "dollar", "fence", "fruit", "game", "key", "moon", "pet", "soccer", "sparkle"}

// unusedAvatar picks the first known avatar no row uses yet, but only when the existing values look like that
// enum (all of them known names); "" = keep the copied value.
func unusedAvatar(db *sql.DB) string {
	rs, err := db.Query("SELECT avatar FROM Profiles")
	if err != nil {
		return ""
	}
	defer rs.Close()
	known := map[string]bool{}
	for _, a := range firefoxAvatars {
		known[a] = true
	}
	used := map[string]bool{}
	for rs.Next() {
		var a sql.NullString
		if rs.Scan(&a) != nil || !known[a.String] {
			return ""
		}
		used[a.String] = true
	}
	for _, a := range firefoxAvatars {
		if !used[a] {
			return a
		}
	}
	return ""
}

// RegisterNew lists a new profile folder where the browser looks for it. A root with a Profile Groups store
// gets a store row and the folder's toolkit.profiles.storeID pref and NO profiles.ini entry (like Firefox's own
// non-launcher members, DESIGN section 27); a root without a store gets the classic profiles.ini entry.
// Allowed while a browser of the root runs (it only adds; DESIGN section 54): refuses when the folder itself is in
// use or when the name is taken. The stamp names the store backup.
func registerNew(root, name, relPath, stamp string) error {
	if StoreOf(root) == "" {
		_, err := registerProfile(root, name, relPath)
		return err
	}
	if name == "" || strings.ContainsAny(name, "\r\n\x00") {
		return errors.New("invalid profile name")
	}
	if err := addTargetBusy(root, relPath); err != nil {
		return err
	}
	for _, p := range readRoot(Root{Path: root}) {
		if p.Name == name {
			return fmt.Errorf("a profile named %q already exists in %s", name, root)
		}
	}
	if _, err := addToStore(root, name, relPath, stamp); err != nil {
		return err
	}
	if err := SetStoreID(root, filepath.Join(root, relPath), false); err != nil {
		return fmt.Errorf("the profile is in the Profile Groups store, but its group id could not be written to prefs.js: %w", err)
	}
	return nil
}

// SwitcherResult reports what AddToSwitcher did.
type SwitcherResult struct {
	StoreBackup string // backup of the store ("" = it already had the row)
	IniBackup   string // backup of profiles.ini ("" = the entry was kept)
	IniKept     string // why the profiles.ini entry stayed ("" = removed)
}

// AddToSwitcher makes a profile listed in profiles.ini (but not in the root's Profile Groups store) show up in
// the browser's profile switcher: store row + storeID pref, then the duplicate [ProfileN] entry is removed
// unless the entry is a default (Default=1 or an [Install...] Default=), where removing it could change which
// profile the browser starts. Refuses while a browser of the root runs.
func addToSwitcher(root, dir, stamp string) (*SwitcherResult, error) {
	if StoreOf(root) == "" {
		return nil, errors.New("this browser has no Profile Groups store, so there is no profile switcher to add it to")
	}
	if p, busy := RootInUse(root); busy {
		return nil, fmt.Errorf("a profile in %s is in use (%s); close the browser first", root, filepath.Base(p))
	}
	dir = filepath.Clean(dir)
	rel, err := filepath.Rel(filepath.Clean(root), dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return nil, fmt.Errorf("%s is not inside %s", dir, root)
	}
	var found *Profile
	for _, p := range readRoot(Root{Path: root}) {
		if filepath.Clean(p.Path) == dir {
			p := p
			found = &p
		}
	}
	if found == nil || !found.Exists {
		return nil, fmt.Errorf("%s is not a profile of %s", dir, root)
	}
	res := &SwitcherResult{}
	if found.Group == "" {
		bak, err := addToStore(root, found.Name, rel, stamp)
		if err != nil {
			return res, err
		}
		res.StoreBackup = bak
	}
	if err := SetStoreID(root, dir, false); err != nil {
		return res, fmt.Errorf("the profile is in the Profile Groups store, but its group id could not be written to prefs.js: %w", err)
	}
	if found.Default || found.Group != "" {
		res.IniKept = "it is a default profile or the group's launcher; its profiles.ini entry stays"
		return res, nil
	}
	bak, err := unregisterProfile(root, dir, stamp)
	switch {
	case errors.Is(err, ErrNotListed):
	case err != nil:
		return res, err
	default:
		res.IniBackup = bak
	}
	return res, nil
}

// RemoveFromStore deletes the row of the profile directory from the root's group store (backup first).
func removeFromStore(root, dir, stamp string) (string, error) {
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
