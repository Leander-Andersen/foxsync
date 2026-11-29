package snapshot

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/prefs"
)

// ApplyInput describes a materialisation. Layers maps policy.Common / policy.Native to the
// manifest being applied; a target that is absent is left alone entirely (files and prefs).
type ApplyInput struct {
	ProfileDir string
	Pol        *policy.Policy
	Layers     map[string]*Manifest
	Blob       func(id string) ([]byte, error) // verified plaintext chunk
}

type ApplyResult struct {
	Written, Deleted int
	Bookmarks        *places.ApplyResult
	Warnings         []string
}

// Materialise writes the layers into the profile directory. The caller has checked that the
// browser is closed and has made a backup. Everything is validated before the first write.
func Materialise(in ApplyInput) (*ApplyResult, error) {
	res := &ApplyResult{}
	type job struct {
		rel   string
		entry FileEntry
		res   policy.Result
	}
	var jobs []job
	owner := map[string]string{}
	for target, m := range in.Layers {
		for rel, e := range m.Files {
			if _, err := fsutil.SafeRel(rel); err != nil {
				return nil, err
			}
			r := in.Pol.ClassifyFile(rel)
			if r.Target == policy.Exclude {
				res.Warnings = append(res.Warnings, "ignored excluded path in snapshot: "+rel)
				continue
			}
			if prev, dup := owner[rel]; dup {
				return nil, fmt.Errorf("path %s appears in both %s and %s", rel, prev, target)
			}
			owner[rel] = target
			jobs = append(jobs, job{rel, e, r})
		}
	}
	// 1. files
	for _, j := range jobs {
		dst, err := fsutil.ResolveUnder(in.ProfileDir, j.rel)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		if err := writeEntry(in, dst, j.rel, j.entry, j.res); err != nil {
			return nil, fmt.Errorf("restore %s: %w", j.rel, err)
		}
		res.Written++
	}
	// 2. files that exist locally in an applied layer but not in the snapshot are removed
	err := Walk(in.ProfileDir, in.Pol, func(rel, abs string, fi fs.FileInfo, r policy.Result) error {
		if _, applied := in.Layers[r.Target]; !applied {
			return nil
		}
		if _, inSnap := owner[rel]; inSnap || rel == "prefs.js" || rel == "places.sqlite" {
			return nil
		}
		if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		res.Deleted++
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 3. prefs.js
	if err := writePrefs(in, res); err != nil {
		return nil, err
	}
	// 4. bookmarks
	if m := in.Layers[policy.Common]; m != nil && m.Bookmarks != nil {
		dbPath := filepath.Join(in.ProfileDir, "places.sqlite")
		if _, err := os.Stat(dbPath); err != nil {
			res.Warnings = append(res.Warnings, "bookmarks not applied: this profile has no places.sqlite yet (start the browser once, then restore again)")
		} else if r, err := places.Apply(dbPath, m.Bookmarks); err != nil {
			res.Warnings = append(res.Warnings, "bookmarks not applied: "+err.Error())
		} else {
			res.Bookmarks = &r
		}
	}
	return res, nil
}

func writeEntry(in ApplyInput, dst, rel string, e FileEntry, r policy.Result) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".foxsync-tmp-")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	var total int64
	for _, id := range e.Chunks {
		b, err := in.Blob(id)
		if err != nil {
			tmp.Close()
			return err
		}
		total += int64(len(b))
		if _, err := tmp.Write(b); err != nil {
			tmp.Close()
			return err
		}
	}
	if total != e.Size {
		tmp.Close()
		return fmt.Errorf("size mismatch (%d != %d)", total, e.Size)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if r.Handler == "extensions" && strings.HasSuffix(rel, ".json") {
		b, err := os.ReadFile(tmpName)
		if err != nil {
			return err
		}
		b = bytes.ReplaceAll(b, []byte(ProfileToken), []byte(in.ProfileDir))
		if err := os.WriteFile(tmpName, b, 0o600); err != nil {
			return err
		}
	}
	if err := os.Chmod(tmpName, fs.FileMode(e.Mode&0o777)); err != nil {
		return err
	}
	mt := timeUnix(e.MTime)
	if err := os.Chtimes(tmpName, mt, mt); err != nil {
		return err
	}
	if policy.IsSQLiteName(rel) {
		for _, side := range []string{"-wal", "-shm", "-journal"} {
			_ = os.Remove(dst + side)
		}
	}
	return os.Rename(tmpName, dst)
}

func writePrefs(in ApplyInput, res *ApplyResult) error {
	if in.Layers[policy.Common] == nil && in.Layers[policy.Native] == nil {
		return nil
	}
	path := filepath.Join(in.ProfileDir, "prefs.js")
	merged := prefs.Map{}
	mode := fs.FileMode(0o600)
	if b, err := os.ReadFile(path); err == nil {
		old, _, _ := prefs.Parse(b)
		for name, v := range old {
			t := in.Pol.ClassifyPref(name)
			if _, applied := in.Layers[t]; t == policy.Exclude || !applied {
				merged[name] = v // device-local or layer not being applied: keep
			}
		}
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
	}
	for _, m := range in.Layers {
		for name, v := range m.Prefs {
			t := in.Pol.ClassifyPref(name)
			if t == policy.Exclude {
				continue
			}
			merged[name] = v
		}
	}
	return fsutil.WriteFileAtomic(path, prefs.Serialise(merged), mode)
}
