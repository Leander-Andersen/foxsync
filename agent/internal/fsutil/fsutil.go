// Package fsutil holds small filesystem helpers: atomic writes, private dirs, path safety.
package fsutil

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// MkdirPrivate creates dir (and parents) with mode 0700. If dir already exists, is a real
// directory (not a symlink) owned by this user and is open to group/other, it is tightened to 0700.
// Only the last component is touched, never its parents. Call it only for foxsync's own directories.
func MkdirPrivate(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(dir); err == nil && fi.IsDir() && fi.Mode().Perm()&0o077 != 0 && ownedByMe(fi) {
		return os.Chmod(dir, 0o700)
	}
	return nil
}

// TightenFile makes an existing regular file (not a symlink) that this user owns private (0600) if it
// is open to group/other. A missing file is not an error.
func TightenFile(name string) error {
	fi, err := os.Lstat(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if fi.Mode().IsRegular() && fi.Mode().Perm()&0o077 != 0 && ownedByMe(fi) {
		return os.Chmod(name, 0o600)
	}
	return nil
}

// WriteFileAtomic writes data to a temp file in the same directory, fsyncs it and renames it over
// name. The file ends up with the given mode.
func WriteFileAtomic(name string, data []byte, mode fs.FileMode) error {
	return writeFile(name, data, mode, true)
}

// WriteFileCache is WriteFileAtomic without waiting for the disk: after a power cut the file can be empty or damaged.
// Only for content that is checked when it is read and can be fetched again.
func WriteFileCache(name string, data []byte, mode fs.FileMode) error {
	return writeFile(name, data, mode, false)
}

func writeFile(name string, data []byte, mode fs.FileMode, durable bool) error {
	dir := filepath.Dir(name)
	tmp, err := os.CreateTemp(dir, ".tmp-"+filepath.Base(name)+"-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if durable {
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			cleanup()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := Rename(tmpName, name); err != nil {
		cleanup()
		return err
	}
	if durable {
		syncDir(dir)
	}
	return nil
}

// Flush waits until the content of a file is on the disk.
func Flush(name string) error {
	f, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// CopyFileAtomic copies src to dst atomically with the given mode.
func CopyFileAtomic(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp-"+filepath.Base(dst)+"-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// SafeRel validates a manifest-supplied relative slash path: no absolute paths, no "..", no
// empty or "." elements, no NUL, no backslashes, and on Windows no component Windows cannot store (see
// WindowsUnsafeName). It returns the cleaned path. Use it before writing a path to disk.
func SafeRel(p string) (string, error) {
	if _, err := SafeRelPortable(p); err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		for _, part := range strings.Split(p, "/") {
			if WindowsUnsafeName(part) {
				return "", fmt.Errorf("path %q cannot be written on Windows", p)
			}
		}
	}
	return p, nil
}

// SafeRelPortable is SafeRel without the Windows name rule: the checks that make a path unsafe on every system. A
// manifest is validated with it, so a file another computer may hold (chrome/a:b.css made on Linux) does not make
// the whole snapshot unreadable on Windows; the Windows rule is applied where files are written.
func SafeRelPortable(p string) (string, error) {
	if p == "" || strings.ContainsAny(p, "\x00\\") || strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("unsafe path %q", p)
	}
	if path.Clean(p) != p {
		return "", fmt.Errorf("unsafe path %q", p)
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("unsafe path %q", p)
		}
	}
	return p, nil
}

var windowsReserved = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true}

// WindowsUnsafeName reports whether one path component cannot be created as a normal file on Windows:
// characters it forbids (which include ":", the NTFS alternate data stream separator), a trailing dot or
// space, or a reserved device name (CON, NUL, COM1, LPT1 ..., with or without an extension). It is OS-neutral so
// it is tested on Linux; SafeRel applies it only when running on Windows.
func WindowsUnsafeName(part string) bool {
	if part == "" || strings.ContainsAny(part, `<>:"|?*`) {
		return true
	}
	for _, r := range part {
		if r < 0x20 {
			return true
		}
	}
	if last := part[len(part)-1]; last == '.' || last == ' ' {
		return true
	}
	stem := part
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	if windowsReserved[stem] {
		return true
	}
	// COM1-COM9 and LPT1-LPT9, also with the superscript digits (COM¹, COM², COM³) that Windows treats as devices too
	if len(stem) >= 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) {
		switch rest := stem[3:]; rest {
		case "1", "2", "3", "4", "5", "6", "7", "8", "9", "\u00b9", "\u00b2", "\u00b3":
			return true
		}
	}
	return false
}

// ResolveUnder joins root and rel and verifies that no existing component of the result is a
// symlink (so a write cannot be redirected outside root).
func ResolveUnder(root, rel string) (string, error) {
	if _, err := SafeRel(rel); err != nil {
		return "", err
	}
	at, err := linkAt(root, rel)
	if err != nil {
		return "", err
	}
	if at != "" {
		return "", fmt.Errorf("refusing to follow symlink at %q", at)
	}
	return filepath.Join(append([]string{root}, strings.Split(rel, "/")...)...), nil
}

// LinkAt is the leading part of rel, below root, that is a link (or anything else that is neither a file nor a folder);
// "" when there is none, or nothing to look at.
func LinkAt(root, rel string) string {
	at, _ := linkAt(root, rel)
	return at
}

func linkAt(root, rel string) (string, error) {
	cur := root
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil // the rest does not exist yet; nothing to follow
		}
		if err != nil {
			return "", err
		}
		// a symlink, and on Windows a junction or any other reparse point (Go reports those as irregular), would let a
		// write land outside root; devices and pipes are never part of a profile
		if fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular|fs.ModeDevice|fs.ModeNamedPipe|fs.ModeSocket) != 0 {
			return strings.Join(parts[:i+1], "/"), nil
		}
	}
	return "", nil
}
