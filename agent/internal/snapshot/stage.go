package snapshot

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"foxsync/internal/crypt"
	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/prefs"
)

const (
	// ProfileToken replaces the absolute profile path inside extensions.json.
	ProfileToken = "${FOXSYNC_PROFILE}"
	maxFileSize  = 512 << 20
)

type StagedFile struct {
	StagePath string // consistent copy under the stage dir
	Mode      fs.FileMode
	MTime     int64
	Size      int64
	Target    string // policy.Common | policy.Native
	Handler   string
}

// Staged is a consistent, private copy of everything syncable in a profile.
type Staged struct {
	Dir       string
	Files     map[string]*StagedFile
	Prefs     map[string]prefs.Map // layer target ("common"|"native") -> prefs
	Bookmarks *places.Tree
	Warnings  []string
}

func (s *Staged) Cleanup() { _ = os.RemoveAll(s.Dir) }

func (s *Staged) warn(f string, a ...any) { s.Warnings = append(s.Warnings, fmt.Sprintf(f, a...)) }

// Walk lists the profile's regular files (slash paths) that the policy does not exclude,
// pruning excluded directories. Symlinks are never followed or synced.
func Walk(profileDir string, pol *policy.Policy, fn func(rel string, abs string, fi fs.FileInfo, res policy.Result) error) error {
	return filepath.WalkDir(profileDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // vanished while walking (browser running)
			}
			return err
		}
		if p == profileDir {
			return nil
		}
		rel, err := filepath.Rel(profileDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if pol.PruneDir(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // symlinks (lock), sockets, ...
		}
		res := pol.ClassifyFile(rel)
		if res.Target == policy.Exclude {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		return fn(rel, p, fi, res)
	})
}

const sqliteMagic = "SQLite format 3\x00"

func isSQLiteFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, len(sqliteMagic))
	if _, err := io.ReadFull(f, b); err != nil {
		return false
	}
	return string(b) == sqliteMagic
}

// Stage copies the syncable files of profileDir into stageRoot/<random>. SQLite databases go
// through VACUUM INTO (never a raw copy of a live WAL DB); prefs.js is parsed and split per the
// policy; bookmarks are extracted from the staged places.sqlite. Any failure on a non-excluded
// file aborts: a silently missing file would look like a deletion on the other machines.
func Stage(profileDir, stageRoot string, pol *policy.Policy) (*Staged, error) {
	if err := fsutil.MkdirPrivate(stageRoot); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(stageRoot, "stage-")
	if err != nil {
		return nil, err
	}
	s := &Staged{Dir: dir, Files: map[string]*StagedFile{}, Prefs: map[string]prefs.Map{policy.Common: {}, policy.Native: {}}}
	ok := false
	defer func() {
		if !ok {
			s.Cleanup()
		}
	}()

	n := 0
	err = Walk(profileDir, pol, func(rel, abs string, fi fs.FileInfo, res policy.Result) error {
		if fi.Size() > maxFileSize {
			s.warn("skipping %s: larger than %d MiB", rel, maxFileSize>>20)
			return nil
		}
		if res.Handler == "prefs" && rel == "prefs.js" {
			b, err := os.ReadFile(abs)
			if err != nil {
				return err
			}
			m, skipped, err := prefs.Parse(b)
			if err != nil {
				return err
			}
			if skipped > 0 {
				s.warn("prefs.js: %d statement(s) could not be parsed and were ignored", skipped)
			}
			for name, v := range m {
				switch pol.ClassifyPref(name) {
				case policy.Common:
					s.Prefs[policy.Common][name] = v
				case policy.Native:
					s.Prefs[policy.Native][name] = v
				}
			}
			return nil
		}
		n++
		dst := filepath.Join(dir, fmt.Sprintf("f%06d", n))
		mode := fi.Mode().Perm()
		switch {
		case policy.IsSQLiteName(rel) && isSQLiteFile(abs):
			if err := places.Backup(abs, dst); err != nil {
				return err
			}
		case res.Handler == "extensions" && strings.HasSuffix(rel, ".json"):
			b, err := os.ReadFile(abs)
			if err != nil {
				return err
			}
			b = bytes.ReplaceAll(b, []byte(profileDir), []byte(ProfileToken))
			if err := os.WriteFile(dst, b, 0o600); err != nil {
				return err
			}
		default:
			if err := copyFile(abs, dst); err != nil {
				return err
			}
		}
		st, err := os.Stat(dst)
		if err != nil {
			return err
		}
		s.Files[rel] = &StagedFile{StagePath: dst, Mode: mode, MTime: fi.ModTime().Unix(), Size: st.Size(), Target: res.Target, Handler: res.Handler}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if f, has := s.Files["places.sqlite"]; has {
		tree, err := places.Extract(f.StagePath)
		if err != nil {
			return nil, err
		}
		s.Bookmarks = tree
	}
	ok = true
	return s, nil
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

// ChunkRef locates one content chunk inside a staged file.
type ChunkRef struct {
	ID   string
	Path string
	Off  int64
	Len  int
}

// Read returns the chunk's plaintext.
func (c ChunkRef) Read() ([]byte, error) {
	f, err := os.Open(c.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, c.Len)
	if _, err := f.ReadAt(buf, c.Off); err != nil && !(errors.Is(err, io.EOF) && c.Len == 0) {
		return nil, err
	}
	return buf, nil
}

// BuildLayer assembles the manifest for one layer. target is policy.Common or policy.Native; the
// native layer holds the browser family's own files and prefs. Chunk ids are HMACs of the
// plaintext chunk; the returned ChunkRefs (deduplicated) say where to read each one.
func BuildLayer(s *Staged, layer, target string, keys *crypt.Keys) (*Manifest, []ChunkRef, error) {
	m := &Manifest{V: ManifestVersion, Layer: layer, Files: map[string]FileEntry{}}
	if len(s.Prefs[target]) > 0 {
		m.Prefs = map[string]any(s.Prefs[target])
	}
	if target == policy.Common && s.Bookmarks != nil {
		m.Bookmarks = s.Bookmarks
	}
	var refs []ChunkRef
	seen := map[string]bool{}
	for rel, f := range s.Files {
		if f.Target != target {
			continue
		}
		fh, err := os.Open(f.StagePath)
		if err != nil {
			return nil, nil, err
		}
		entry := FileEntry{Mode: uint32(f.Mode), MTime: f.MTime, Size: f.Size, Chunks: []string{}}
		buf := make([]byte, crypt.ChunkSize)
		var off int64
		for {
			n, err := io.ReadFull(fh, buf)
			if n > 0 {
				id := keys.BlobID(buf[:n])
				entry.Chunks = append(entry.Chunks, id)
				if !seen[id] {
					seen[id] = true
					refs = append(refs, ChunkRef{ID: id, Path: f.StagePath, Off: off, Len: n})
				}
				off += int64(n)
			}
			if err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					break
				}
				fh.Close()
				return nil, nil, err
			}
		}
		fh.Close()
		if off != f.Size {
			return nil, nil, fmt.Errorf("staged size mismatch for %s", rel)
		}
		m.Files[rel] = entry
	}
	return m, refs, nil
}
