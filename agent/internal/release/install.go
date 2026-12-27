package release

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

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
	res := &Result{From: InstalledVersion(exe), To: m.Version}
	if f := u.floor(); f != "" {
		if c, err := Compare(m.Version, f); err == nil && c < 0 {
			return res, fmt.Errorf("%w: %s is older than %s", ErrBelowFloor, m.Version, f)
		}
	}
	if res.From != "" {
		if c, err := Compare(res.From, m.Version); err == nil && c > 0 {
			return res, nil
		}
	}
	if u.holds(m, exe) {
		u.raiseFloor(m.MinVersion)
		return res, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return res, fmt.Errorf("cannot make the folder %s: %w", dir, err)
	}
	return res, u.place(ctx, m, exe, res)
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
