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
	"foxsync/internal/ini"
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
	if pid := browserProcessFor(root); pid > 0 {
		return fmt.Sprintf("a browser process (pid %d) started with this folder", pid), true
	}
	return "", false
}

// addTargetBusy is the guard of operations that only ADD a profile folder and its list entries: a running browser
// of the root does not drop such entries (DESIGN section 54), so only the target folder itself must not be in use.
func addTargetBusy(root, relPath string) error {
	dir := filepath.Join(root, relPath)
	if in, why := InUse(dir); in {
		return fmt.Errorf("the profile folder %s is in use (%s)", filepath.Base(dir), why)
	}
	return nil
}

// RenumberProfiles makes the [ProfileN] sections of a profiles.ini contiguous from 0 in file order. Firefox's
// profile service reads Profile0, Profile1, ... and stops at the first missing index, so a gap hides every
// later profile. Only the section headers change; everything else is kept byte for byte.
func RenumberProfiles(data []byte) []byte {
	lines := strings.SplitAfter(string(data), "\n")
	k := 0
	changed := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		m := profileHdrRE.FindStringSubmatch(t)
		if m == nil {
			continue
		}
		if n, _ := strconv.Atoi(m[1]); n != k {
			eol := l[len(strings.TrimRight(l, "\r\n")):]
			lines[i] = fmt.Sprintf("[Profile%d]", k) + eol
			changed = true
		}
		k++
	}
	if !changed {
		return data
	}
	return []byte(strings.Join(lines, ""))
}

var profileHdrRE = regexp.MustCompile(`^\[Profile(\d+)\]$`)

// ErrNotListed: the profile directory has no [ProfileN] section in profiles.ini.
var ErrNotListed = errors.New("not listed in profiles.ini")

// RegisterProfile adds a new [ProfileN] section (Name, IsRelative=1, Path) to root/profiles.ini
// and returns the section's index. Everything already in the file (unknown keys, [Install...],
// [General], comments, ordering) is kept byte for byte; the write is atomic. Adding is allowed while a
// browser runs in the root (it keeps the entry: DESIGN section 54); it refuses when the new folder itself
// is in use, when the name is taken, or when a running browser would need the existing sections renumbered.
func registerProfile(root, name, relPath string) (int, error) {
	if name == "" || strings.ContainsAny(name, "\r\n\x00") {
		return 0, errors.New("invalid profile name")
	}
	if relPath == "" || strings.ContainsAny(relPath, "\r\n\x00\\") || filepath.IsAbs(relPath) || strings.Contains(relPath, "..") {
		return 0, errors.New("invalid profile path")
	}
	if err := addTargetBusy(root, relPath); err != nil {
		return 0, err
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
	if renum := RenumberProfiles(data); string(renum) != string(data) {
		// a gap would hide the new (and every later) profile from the browser; rewriting existing sections is not
		// an add, so it waits until the browser is closed
		if p, busy := RootInUse(root); busy {
			return 0, fmt.Errorf("profiles.ini of %s has gaps in its numbering and must be renumbered first, which needs the browser closed (%s is in use): %w", root, filepath.Base(p), ErrRootBusy)
		}
		data = renum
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

// UnregisterProfile removes the [ProfileN] section of root/profiles.ini whose directory is dir. Everything
// else in the file is kept byte for byte (other sections, [Install...], comments, line endings); the write is
// atomic and the previous file is saved as profiles.ini.foxsync-bak-<stamp> first. It refuses while any
// profile of the root is in use (a running browser rewrites profiles.ini on exit). Returns the backup path.
func unregisterProfile(root, dir, stamp string) (string, error) {
	if p, busy := RootInUse(root); busy {
		return "", fmt.Errorf("a profile in %s is in use (%s); close the browser first", root, filepath.Base(p))
	}
	file := filepath.Join(root, "profiles.ini")
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	text := string(data)
	lines := strings.SplitAfter(text, "\n")
	var out strings.Builder
	removed := false
	i := 0
	for i < len(lines) {
		l := lines[i]
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[Profile") && strings.HasSuffix(t, "]") {
			j := i + 1
			for j < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[j]), "[") {
				j++
			}
			block := strings.Join(lines[i:j], "")
			secs := ini.Parse([]byte(block))
			match := false
			for _, s := range secs {
				if s.Keys["Path"] != "" && resolve(root, s.Keys["Path"], s.Keys["IsRelative"] == "1") == filepath.Clean(dir) {
					match = true
				}
			}
			if match {
				removed = true
				i = j
				continue
			}
			out.WriteString(block)
			i = j
			continue
		}
		out.WriteString(l)
		i++
	}
	if !removed {
		return "", fmt.Errorf("%s is %w (%s)", dir, ErrNotListed, file)
	}
	backup := file + ".foxsync-bak-" + stamp
	if err := fsutil.WriteFileAtomic(backup, data, 0o600); err != nil {
		return "", err
	}
	mode := fs.FileMode(0o644)
	if fi, e := os.Stat(file); e == nil {
		mode = fi.Mode().Perm()
	}
	if err := fsutil.WriteFileAtomic(file, RenumberProfiles([]byte(out.String())), mode); err != nil {
		return backup, err
	}
	// the removed section may have been the profile picker's pointer or the install default (DESIGN section 41)
	_, _ = ensureAnchor(root, stamp+"-anchor")
	return backup, nil
}
