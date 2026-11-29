package discover

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"foxsync/internal/fsutil"
)

var profileSecRE = regexp.MustCompile(`(?m)^\[Profile(\d+)\][ \t]*\r?$`)

// RootInUse returns the first profile of root (by profiles.ini) that a browser has open.
func RootInUse(root string) (string, bool) {
	r := Root{Path: root}
	for _, p := range readRoot(r) {
		if p.Exists {
			if in, _ := InUse(p.Path); in {
				return p.Path, true
			}
		}
	}
	return "", false
}

// RegisterProfile adds a new [ProfileN] section (Name, IsRelative=1, Path) to root/profiles.ini
// and returns the section's index. Everything already in the file (unknown keys, [Install...],
// [General], comments, ordering) is kept byte for byte; the write is atomic. It refuses when any
// profile of the root is in use (a running browser rewrites profiles.ini on exit and would drop
// the entry) or when the name is taken.
func RegisterProfile(root, name, relPath string) (int, error) {
	if name == "" || strings.ContainsAny(name, "\r\n\x00") {
		return 0, errors.New("invalid profile name")
	}
	if relPath == "" || strings.ContainsAny(relPath, "\r\n\x00\\") || filepath.IsAbs(relPath) || strings.Contains(relPath, "..") {
		return 0, errors.New("invalid profile path")
	}
	if p, busy := RootInUse(root); busy {
		return 0, fmt.Errorf("a profile in %s is in use (%s); close the browser first", root, filepath.Base(p))
	}
	file := filepath.Join(root, "profiles.ini")
	data, err := os.ReadFile(file)
	mode := fs.FileMode(0o644)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		data = []byte("[General]\nStartWithLastProfile=1\nVersion=2\n")
	case err != nil:
		return 0, err
	default:
		if fi, e := os.Stat(file); e == nil {
			mode = fi.Mode().Perm()
		}
	}
	for _, p := range readRoot(Root{Path: root}) {
		if p.Name == name {
			return 0, fmt.Errorf("a profile named %q already exists in %s", name, root)
		}
	}
	next := 0
	for _, m := range profileSecRE.FindAllSubmatch(data, -1) {
		if n, _ := strconv.Atoi(string(m[1])); n >= next {
			next = n + 1
		}
	}
	out := append([]byte(nil), data...)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	out = append(out, []byte(fmt.Sprintf("\n[Profile%d]\nName=%s\nIsRelative=1\nPath=%s\n", next, name, relPath))...)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return 0, err
	}
	if err := fsutil.WriteFileAtomic(file, out, mode); err != nil {
		return 0, err
	}
	return next, nil
}
