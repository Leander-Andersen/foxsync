package release

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/platform"
)

// ProgramName is the file name under which this program is installed (release file name as given, "" for this machine's).
func ProgramName(file string) string {
	if file == "" {
		file = FileName()
	}
	if file == WindowsFile {
		return "foxsync.exe"
	}
	return "foxsync"
}

// InstallInto installs the release of the verified manifest m into dir, whether or not foxsync is there already: what
// `foxsync setup` does, with the checks and the swap of an update. A newer installed version is left alone (From is that
// version, Updated false), and files that already are the release's are left alone too, so that a repair keeps the
// previous version for a roll back. Anything missing or changed makes both programs be put in place again.
func (u *Updater) InstallInto(ctx context.Context, m *Manifest, dir string) (*Result, error) {
	exe := filepath.Join(dir, ProgramName(u.File))
	res := &Result{To: m.Version}
	if f := u.floor(); f != "" {
		if c, err := Compare(m.Version, f); err == nil && c < 0 {
			return res, fmt.Errorf("%w: %s is older than %s", ErrBelowFloor, m.Version, f)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return res, fmt.Errorf("cannot make the folder %s: %w", dir, err)
	}
	unlock, err := platform.LockDir(dir)
	if err != nil {
		return res, err
	}
	defer unlock()
	removeLeftovers(dir)
	have, own, err := u.installed(exe)
	if err != nil {
		return res, err
	}
	res.From = have
	if have != "" {
		if c, err := Compare(have, m.Version); err == nil && c > 0 {
			if own == "" { // the newer one is damaged or partly gone, and the server's cannot take its place
				return res, fmt.Errorf("a newer foxsync (%s) was installed here and part of it is missing or damaged; this server offers %s, which is older. Nothing was changed", have, m.Version)
			}
			return res, nil
		}
	}
	if u.holds(m, exe) {
		u.raiseFloor(m.MinVersion)
		return res, nil
	}
	return res, u.place(ctx, m, exe, res)
}

// versionTimeout is how long an installed program may take to say its version: a loaded computer or an antivirus scan
// of a new file takes long (a variable for tests).
var versionTimeout = 30 * time.Second

// installed is the highest version known of what is in place of exe ("" nothing, or nothing that can be told), and own
// what exe itself says. A program that is there and does not answer in time is an error: it may be the newer one.
func (u *Updater) installed(exe string) (highest, own string, err error) {
	paths := []string{exe}
	if companionOf(u.fileName()) != "" {
		paths = append(paths, filepath.Join(filepath.Dir(exe), platform.GUIName))
	}
	there := false
	take := func(v string) {
		if c, err := Compare(v, highest); v != "" && (highest == "" || err == nil && c > 0) {
			highest = v
		}
	}
	for i, p := range paths {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		there = true
		v, late := programVersion(p, versionTimeout)
		if late {
			return "", "", fmt.Errorf("the installed foxsync did not answer, so it is not replaced. Try again in a moment")
		}
		if i == 0 {
			own = v
		}
		take(v)
	}
	if there && len(paths) > 1 { // what the last install or update wrote down
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(exe), pairMarkerName)); err == nil {
			if v := strings.TrimSpace(string(b)); versionRE.MatchString(v) {
				take(v)
			}
		}
	}
	return highest, own, nil
}

// removeLeftovers deletes downloads that a setup or an update which was killed left behind. A running one is younger.
func removeLeftovers(dir string) {
	old, _ := filepath.Glob(filepath.Join(dir, ".foxsync-update-*"))
	for _, p := range old {
		if fi, err := os.Lstat(p); err == nil && time.Since(fi.ModTime()) > 24*time.Hour {
			_ = os.Remove(p)
		}
	}
}

// holds: the programs on disk are exactly the files of m.
func (u *Updater) holds(m *Manifest, exe string) bool {
	names := map[string]string{u.fileName(): exe}
	if c := companionOf(u.fileName()); c != "" {
		names[c] = filepath.Join(filepath.Dir(exe), platform.GUIName)
	}
	for name, path := range names {
		f, err := os.Open(path)
		if err != nil {
			return false
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		_ = f.Close()
		if err != nil || hex.EncodeToString(h.Sum(nil)) != m.Files[name].SHA256 {
			return false
		}
	}
	return !u.pairBrokenAt(exe, m.Version)
}
