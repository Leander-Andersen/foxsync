package discover

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"

	"foxsync/internal/fsutil"
)

// The picker look of one profile (DESIGN section 45): the avatar and theme columns of its row in the root's Profile
// Groups store. A custom avatar is an image file in "<root>/Profile Groups/avatars/<avatar>".

// LookRow is a profile's picker row (without name and path).
type LookRow struct {
	Avatar     string
	AvatarData []byte // custom avatar image, when the avatar names a file in the avatars folder
	ThemeID    string
	ThemeFg    string
	ThemeBg    string
}

const maxAvatarFile = 512 << 10

var avatarFileRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)

func avatarsDir(root string) string { return filepath.Join(root, "Profile Groups", "avatars") }

// ReadLook returns the picker row of the profile folder dir, when dir is a member of the root's store.
func ReadLook(root, dir string) (*LookRow, bool) {
	id := StoreOf(root)
	if id == "" {
		return nil, false
	}
	rows, err := readStoreLooks(storeFile(root, id))
	if err != nil {
		return nil, false
	}
	want := filepath.Clean(dir)
	for p, r := range rows {
		if resolve(root, p, false) != want {
			continue
		}
		if r.Avatar != "" && avatarFileRE.MatchString(r.Avatar) && r.Avatar != "." && r.Avatar != ".." {
			f := filepath.Join(avatarsDir(root), r.Avatar)
			if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() && fi.Size() <= maxAvatarFile {
				r.AvatarData, _ = os.ReadFile(f)
			}
		}
		return r, true
	}
	return nil, false
}

// readStoreLooks reads path -> look of every row, from a private copy (see readStore).
func readStoreLooks(path string) (map[string]*LookRow, error) {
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
	rs, err := db.Query(`SELECT path, avatar, themeId, themeFg, themeBg FROM Profiles`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[string]*LookRow{}
	for rs.Next() {
		var p, a, t, fg, bg sql.NullString
		if err := rs.Scan(&p, &a, &t, &fg, &bg); err != nil {
			return nil, err
		}
		if p.String != "" {
			out[p.String] = &LookRow{Avatar: a.String, ThemeID: t.String, ThemeFg: fg.String, ThemeBg: bg.String}
		}
	}
	return out, rs.Err()
}

// ErrNotMember: the folder has no row in a Profile Groups store of its root (a classic profiles.ini profile).
var ErrNotMember = errors.New("not in a profile group")

// WriteLook sets the picker row of the profile folder dir to look (avatar and theme columns only). Refused while a
// browser of the root runs (ErrRootBusy); the store is backed up first; nothing is written when the row already
// matches. A custom avatar image is written into the avatars folder (never overwriting a different file).
func WriteLook(root, dir string, look LookRow, stamp string) (changed bool, err error) {
	defer lockRoot(root)()
	id := StoreOf(root)
	if id == "" {
		return false, ErrNotMember
	}
	file := storeFile(root, id)
	rows, err := readStoreLooks(file)
	if err != nil {
		return false, err
	}
	want := filepath.Clean(dir)
	rel := ""
	var cur *LookRow
	for p, r := range rows {
		if resolve(root, p, false) == want {
			rel, cur = p, r
			break
		}
	}
	if cur == nil {
		return false, ErrNotMember
	}
	if look.Avatar == "" {
		look.Avatar = cur.Avatar
	}
	if look.ThemeID == "" {
		look.ThemeID = cur.ThemeID
	}
	if look.ThemeFg == "" || look.ThemeBg == "" {
		look.ThemeFg, look.ThemeBg = cur.ThemeFg, cur.ThemeBg
	}
	if cur.Avatar == look.Avatar && cur.ThemeID == look.ThemeID && cur.ThemeFg == look.ThemeFg && cur.ThemeBg == look.ThemeBg {
		return false, nil
	}
	if _, busy := RootInUse(root); busy {
		return false, ErrRootBusy
	}
	if len(look.AvatarData) > 0 {
		if !avatarFileRE.MatchString(look.Avatar) || look.Avatar == "." || look.Avatar == ".." || len(look.AvatarData) > maxAvatarFile {
			return false, errors.New("unusable custom avatar")
		}
		f := filepath.Join(avatarsDir(root), look.Avatar)
		if old, err := os.ReadFile(f); err != nil || string(old) != string(look.AvatarData) {
			if err == nil {
				return false, errors.New("a different custom avatar file has that name")
			}
			if err := os.MkdirAll(avatarsDir(root), 0o700); err != nil {
				return false, err
			}
			if err := fsutil.WriteFileAtomic(f, look.AvatarData, 0o600); err != nil {
				return false, err
			}
		}
	}
	if _, err := backupStore(file, stamp); err != nil {
		return false, err
	}
	db, err := openStore(file)
	if err != nil {
		return false, err
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE Profiles SET avatar = ?, themeId = ?, themeFg = ?, themeBg = ? WHERE path = ?`,
		look.Avatar, look.ThemeID, look.ThemeFg, look.ThemeBg, rel); err != nil {
		return false, err
	}
	return true, checkpoint(db)
}
