package snapshot

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/policy"
)

// File index (PF-1). After a successful push the agent remembers, per linked profile, what it
// saw of every syncable file (size, mtime, ctime, inode, mode) and the chunk ids it computed for
// it. The next stage stats the tree first: a file whose signature is unchanged keeps its chunk ids
// and is neither copied, VACUUMed nor hashed again; when nothing at all changed, staging is skipped.
//
// The index is only ever an accelerator. Every doubt means the full path: a missing or unreadable
// index, a different agent version, policy, key or platform set, a signature that cannot be taken
// (some file systems), a file modified within RacyWindow of being staged, a SQLite database that has a
// -wal/-journal/-shm side file, or a deferred (locked) file.

// IndexVersion is the on-disk format; bump it to invalidate every index.
const IndexVersion = 2 // 2: chunk lengths (content-defined chunks)

// RacyWindow: a file whose mtime lies this close to the moment it was staged may still change
// within the same timestamp tick without its signature changing, so it is never trusted.
const RacyWindow = 2 * time.Second

// AgentVersion is set by the main package (the build version); an index written by another
// version is ignored.
var AgentVersion string

// Stats counts the expensive work done by Stage and BuildLayer (read in tests and diagnostics).
var Stats struct {
	Copied atomic.Int64 // files copied or VACUUMed into a stage dir
	Hashed atomic.Int64 // files whose content was hashed in BuildLayer
}

// FileSig is the cheap fingerprint of a file.
type FileSig struct {
	Dev     uint64 `json:"dev"`
	Ino     uint64 `json:"ino"`
	Size    int64  `json:"size"`
	MTimeNs int64  `json:"mtime_ns"`
	CTimeNs int64  `json:"ctime_ns"`
	Mode    uint32 `json:"mode"`
}

// IndexEntry is what is remembered about one file.
type IndexEntry struct {
	Sig FileSig `json:"sig"`
	// Hashed: Chunks/StagedSize are valid (the file went into a layer last time).
	Hashed     bool     `json:"hashed,omitempty"`
	StagedSize int64    `json:"staged_size,omitempty"`
	Chunks     []string `json:"chunks,omitempty"`
	Lens       []int    `json:"lens,omitempty"` // plaintext length of each chunk
	// Plain: the staged bytes equal the source bytes (a plain or raw copy), so the live file can
	// serve the chunks if one has to be uploaded again. False for VACUUMed databases.
	Plain bool `json:"plain,omitempty"`
	// Unsafe: never trust this entry (racy mtime, SQLite side files, signature changed while staging).
	Unsafe bool `json:"unsafe,omitempty"`
	// NoReuse: what was staged is not the file's own content; the signature still says whether it changed.
	NoReuse bool `json:"noReuse,omitempty"`
}

// LayerNote is what the last successful push said about one layer.
type LayerNote struct {
	Base  string `json:"base"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

type FileIndex struct {
	V   int    `json:"v"`
	Env string `json:"env"` // see IndexEnv
	// Complete: the stage had no deferred file and no warnings, so "nothing changed" is a sound
	// verdict. Without it the index only helps to skip copying and hashing.
	Complete bool                 `json:"complete"`
	Layers   map[string]LayerNote `json:"layers"`
	// Bookmarks as extracted from places.sqlite at the time, so an unchanged places.sqlite need not be
	// copied just to read them again.
	Bookmarks *places.Tree          `json:"bookmarks,omitempty"`
	Files     map[string]IndexEntry `json:"files"`
}

// IndexEnv fingerprints everything that makes an index meaningless when it differs: agent version,
// policy, key, platform versions, profile path and layer set.
func IndexEnv(parts ...string) string {
	h := sha256.New()
	h.Write([]byte(AgentVersion))
	for _, p := range parts {
		h.Write([]byte{0})
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// LoadIndex reads an index file; anything unusable yields nil.
func LoadIndex(path, env string) *FileIndex {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var idx FileIndex
	if json.Unmarshal(b, &idx) != nil || idx.V != IndexVersion || idx.Env != env || idx.Files == nil {
		return nil
	}
	return &idx
}

// SaveIndex writes the index atomically (0600 in a private directory).
func SaveIndex(path string, idx *FileIndex) error {
	idx.V = IndexVersion
	b, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	if err := fsutil.MkdirPrivate(filepath.Dir(path)); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, b, 0o600)
}

// sideFiles are the SQLite companions whose presence means the main file alone is not the truth.
var sideFiles = []string{"-wal", "-journal", "-shm"}

func hasSideFiles(abs string) bool {
	for _, s := range sideFiles {
		if _, err := os.Lstat(abs + s); err == nil {
			return true
		}
	}
	return false
}

func racy(fi fs.FileInfo, now time.Time) bool {
	d := now.Sub(fi.ModTime())
	return d < RacyWindow && d > -RacyWindow
}

var errChanged = errors.New("profile changed")

// IndexUnchanged reports whether a complete index still describes the profile exactly: the same
// set of syncable files, every signature equal, nothing racy or unsafe, no SQLite side files.
// It only stats; nothing is read, copied or hashed. live = the browser has the profile open.
func IndexUnchanged(profileDir string, pol *policy.Policy, idx *FileIndex, live bool) bool {
	if idx == nil || !idx.Complete {
		return false
	}
	seen := 0
	err := Walk(profileDir, pol, func(rel, abs string, fi fs.FileInfo, res policy.Result) error {
		e, ok := idx.Files[rel]
		if !ok || e.Unsafe {
			return errChanged
		}
		sig, ok := fileSig(abs, fi)
		if !ok || sig != e.Sig {
			return errChanged
		}
		if policy.IsSQLiteName(rel) && (lateTimes && live || hasSideFiles(abs)) {
			return errChanged
		}
		seen++
		return nil
	})
	// the add-ons' blocking rules are synced but not walked (dnr.go)
	rules, _ := os.ReadDir(filepath.Join(profileDir, "extension-dnr"))
	for _, de := range rules {
		fi, ferr := de.Info()
		if ferr != nil || !fi.Mode().IsRegular() || !strings.HasSuffix(de.Name(), dnrExt) {
			continue
		}
		e, ok := idx.Files[dnrDir+de.Name()]
		if sig, sok := fileSig(filepath.Join(profileDir, "extension-dnr", de.Name()), fi); !ok || !sok || e.Unsafe || sig != e.Sig {
			return false
		}
		seen++
	}
	return err == nil && seen == len(idx.Files)
}

// CopyAgain keeps the index from standing in for f the next time: it was compared by its rows, which takes a copy.
func (s *Staged) CopyAgain(f *StagedFile) {
	for rel, x := range s.byRel {
		if r := s.rec[rel]; x == f && r != nil {
			r.NoReuse = true
		}
	}
}

// Index returns the index of this stage; the caller fills Layers and Env. Chunk ids are known
// only after BuildLayer ran for every layer.
func (s *Staged) Index(env string) *FileIndex {
	idx := &FileIndex{V: IndexVersion, Env: env, Complete: len(s.Deferred) == 0 && len(s.Warnings) == 0 && len(s.Notes) == 0 && !s.skipped,
		Layers: map[string]LayerNote{}, Files: make(map[string]IndexEntry, len(s.rec))}
	idx.Bookmarks = s.Bookmarks
	for rel, r := range s.rec {
		e := *r
		if sf := s.byRel[rel]; sf != nil && sf.Chunks != nil && !e.Unsafe && !e.NoReuse {
			e.Hashed, e.StagedSize, e.Chunks, e.Lens, e.Plain = true, sf.Size, sf.Chunks, sf.Lens, sf.Plain
		} else {
			e.Hashed, e.StagedSize, e.Chunks, e.Lens, e.Plain = false, 0, nil, nil, false
		}
		idx.Files[rel] = e
	}
	return idx
}
