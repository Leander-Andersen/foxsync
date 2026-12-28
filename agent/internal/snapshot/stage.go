package snapshot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"foxsync/internal/cdc"
	"foxsync/internal/crypt"
	"foxsync/internal/extcompat"
	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/prefs"
	"foxsync/internal/testknob"
)

const (
	// ProfileToken replaces the absolute profile path inside extensions.json.
	ProfileToken = "${FOXSYNC_PROFILE}"
)

// maxFileSize is the largest file that syncs. Tests lower it instead of writing half a gigabyte.
func maxFileSize() int64 { return testknob.Bytes("FOXSYNC_TEST_MAX_FILE_BYTES", 512<<20) }

type StagedFile struct {
	StagePath string // consistent copy under the stage dir
	Mode      fs.FileMode
	MTime     int64
	Size      int64
	Target    string // policy.Common | policy.Native
	Handler   string
	// Permissions: permissions.sqlite, compared by its rows (DESIGN section 73).
	Permissions bool
	Timed       []places.PermKey // its permissions that have only a timed row here

	// Index reuse (PF-1). Reused: nothing was copied; Chunks are the chunk ids remembered from the
	// last successful push (StagePath is empty). SrcPath is the live source file when the staged
	// bytes equal it (Plain); a chunk that has to be uploaded again is then read from there and
	// verified against its id.
	Reused  bool
	Plain   bool
	SrcPath string
	Chunks  []string // set by BuildLayer (or taken from the index)
	Lens    []int    // plaintext length of each chunk (content-defined, so not derivable from Size)
}

// StagedExt is one extension of the profile, ready to become an ExtRecord.
type StagedExt struct {
	Entry   map[string]json.RawMessage
	XPI     *StagedFile
	Storage map[string]*StagedFile // ExtRecord.Storage keys
	Target  string                 // policy.Common | policy.Native
}

// StageOpts tunes Stage.
type StageOpts struct {
	// Platform maps a browser family to its Gecko platform version (see extcompat). An extension
	// is "common" only if its manifest admits every known platform version.
	Platform map[string]string
	// Live says the browser has the profile open. A SQLite file that stays locked after a short
	// wait is then deferred instead of failing the snapshot (see Staged.Deferred). When false a
	// locked file is a real error.
	Live bool
	// ReadOnly never opens a database of the profile with SQLite (that writes its -shm and can create a -wal): the
	// files are copied and the copy is opened. foxsync doctor uses it.
	ReadOnly bool
	// Ctx, when set, ends the staging between two files.
	Ctx context.Context
	// LiveWait is the total time a live stage may spend waiting for locked databases (default
	// LiveBusyTotal); each locked file waits at most LiveBusyEach.
	LiveWait time.Duration
	// Index, when set, lets files whose size/mtime/ctime/inode are unchanged since the last
	// successful push skip the copy and the hashing (see index.go). Nil = full stage.
	Index *FileIndex
}

// Busy-wait budget of a live stage: a few hundred ms per locked file, ~2 s for the whole profile.
const (
	LiveBusyEach  = 500 * time.Millisecond
	LiveBusyTotal = 2 * time.Second
)

// DeferredFile is a SQLite file the browser held locked during a live snapshot. It is neither
// staged nor copied raw; the manifest carries the base snapshot's entry for it (CarryDeferred).
//
// A file that could not be read or backed up at all (Reason set) travels the same way: it is left out
// of this snapshot and the base entry is carried, so it is never mistaken for a deletion. It is not
// "deferred until the browser closes" though; SkippedFor reports it as a warning instead.
type DeferredFile struct {
	Rel    string // slash path in the profile
	Target string // policy layer target of the file
	Reason string // "" = the browser held it locked; else why it cannot be read
	// TooLarge: left out for its size, not because anything is wrong with it.
	TooLarge bool
	// Link: a link (or a junction) stands there, a file or a whole folder: what is below it is left out too.
	Link bool
}

// srcError marks a failure to read a file's source (as opposed to writing our own staging copy).
type srcError struct{ err error }

func (e srcError) Error() string { return e.err.Error() }
func (e srcError) Unwrap() error { return e.err }

// skippableFile says whether a failed stage of one file may be turned into "leave this file out and
// warn". Never for places.sqlite (bookmark merges) or prefs.js (pref merges): without them a snapshot
// would silently lose bookmarks/prefs, so those stay a hard error (or a lock deferral). Never for
// failures of our own staging area (disk full, no permission in the stage dir).
func skippableFile(rel string, res policy.Result, err error) bool {
	if rel == "places.sqlite" || res.Handler == "prefs" || rel == "prefs.js" {
		return false
	}
	var se srcError
	if errors.As(err, &se) {
		return true
	}
	m := err.Error()
	if strings.Contains(m, "sqlite backup of") {
		return !strings.Contains(m, "disk is full") && !strings.Contains(m, "SQLITE_FULL")
	}
	return false
}

// steadyTries is how often a file that is being written is read again, steadyWait how long a write may take.
const (
	steadyTries = 5
	steadyWait  = 20 * time.Millisecond
)

// settled says whether the file at path is another one than the one that was read (was). A file written this very
// moment may still be half written, so it is looked at again a little later. One that became empty just now is never
// settled: a program that writes a file empties it first, and on a busy computer the rest can take its time.
func settled(path string, was fs.FileInfo) (now fs.FileInfo, changed bool) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, false // gone, or not to be looked at: what was read is the last there was
	}
	emptied := func() bool { return fi.Size() == 0 && racy(fi, time.Now()) }
	if d := time.Since(fi.ModTime()); d >= 0 && d < steadyWait || emptied() {
		time.Sleep(steadyWait)
		if fi, err = os.Lstat(path); err != nil {
			return nil, false
		}
	}
	a, _ := sigOf(was) // empty where the system has none (Windows): size and time are compared then
	b, _ := sigOf(fi)
	return fi, fi.Mode().IsRegular() && (a != b || was.Size() != fi.Size() || !was.ModTime().Equal(fi.ModTime()) || emptied())
}

// errBeingWritten: the file changed during every try to read it. Half of what is being written is no version of it.
var errBeingWritten = errors.New("it is being written")

// readSteady reads a small file that may be written at the same time. One that does not stay the same is an error: the
// settings and bookmarks in it must never be taken half, so the round fails and the next one reads it again.
func readSteady(path string) ([]byte, error) {
	for try := 1; ; try++ {
		was, serr := os.Lstat(path)
		b, err := os.ReadFile(path)
		if err != nil || serr != nil {
			return b, err
		}
		if _, changed := settled(path, was); !changed {
			return b, nil
		}
		if try == steadyTries {
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), errBeingWritten)
		}
	}
}

// copySteady is copyFile for a file that may be written at the same time; fi is the file as it was before. It returns
// what the file was when the copy that stayed was taken. A file that never stays the same is a source error.
func copySteady(src, dst string, fi fs.FileInfo) (fs.FileInfo, error) {
	for try := 1; ; try++ {
		if err := copyFile(src, dst); err != nil {
			return fi, err
		}
		now, changed := settled(src, fi)
		if !changed {
			return fi, nil
		}
		_ = os.Remove(dst)
		if try == steadyTries {
			return fi, srcError{errBeingWritten}
		}
		fi = now
	}
}

// oneLineReason keeps a warning on a single line.
func oneLineReason(err error) string {
	return strings.Join(strings.Fields(err.Error()), " ")
}

// Staged is a consistent, private copy of everything syncable in a profile.
type Staged struct {
	Fam       string // "" = Firefox family, FamChromium (DESIGN section 53)
	Dir       string
	Files     map[string]*StagedFile
	Exts      map[string]*StagedExt
	started   time.Time // when the staging began
	ExtSchema int
	Prefs     map[string]prefs.Map // layer target ("common"|"native") -> prefs
	Bookmarks *places.Tree
	// HistoryChoice: the history choice put into the shared layer being sent (design 115).
	HistoryChoice string
	Store         *StoreState       // Chromium only: what the profile has from a store; nil = not read
	Shared        map[string]string // the store items the engine put into the shared layer
	Warnings      []string
	// LeftPrefs counts the settings the rules do not sync (for the detailed diagnostics).
	LeftPrefs int
	// Chromium: the settings of this very file that are there but not sent (by their value), and the ones its browser
	// protects with a MAC. Neither is a removal (CarryChromiumPrefs).
	heldPrefs map[string]bool
	tracked   map[string]bool
	// Notes: what is not synced by its nature, not because something is wrong (an unpacked extension).
	Notes []string
	// Deferred lists files left out of this snapshot because the browser held them locked
	// (live stage only), sorted by path.
	Deferred []DeferredFile
	// deferredExt: extension id -> storage keys of deferred extension storage files.
	deferredExt map[string][]string
	// rec: what was seen of every walked file (for the next index); byRel: its StagedFile.
	rec     map[string]*IndexEntry
	byRel   map[string]*StagedFile
	skipped bool // a file was skipped (too large): never "complete"
	// What could not be read into records and so must be taken from the base (CarryDeferred): settings of an
	// unparsable statement, the list of extensions, or one listed extension without its file.
	keepPrefs, keepExts bool
	keepExt             map[string]bool
	uuids               map[string]string // extension id -> profile-local uuid
}

// skip leaves a file out although it is there, and says why. It travels like an unreadable file: the base entry is
// carried, so it is never mistaken for a deletion.
func (s *Staged) skip(rel, target, reason string) {
	s.skipped = true
	s.Deferred = append(s.Deferred, DeferredFile{Rel: rel, Target: target, Reason: reason})
}

// LeaveOut takes rel out of the snapshot, so that the synced version stays, and says why.
func (s *Staged) LeaveOut(rel, target, reason string) {
	delete(s.Files, rel)
	s.skip(rel, target, reason)
}

func (s *Staged) skipTooLarge(rel, target string) {
	s.skip(rel, target, tooLarge())
	s.Deferred[len(s.Deferred)-1].TooLarge = true
}

func tooLarge() string { return fmt.Sprintf("larger than %d MB", maxFileSize()>>20) }

// TooLargeFor returns the files of the layer that are over the size limit.
func (s *Staged) TooLargeFor(target string) []string {
	var out []string
	for _, d := range s.Deferred {
		if d.Target == target && d.TooLarge {
			out = append(out, d.Rel)
		}
	}
	return out
}

const linkReason = "it is a link, which foxsync does not follow; the synced version is kept"

// skipLink leaves out what a link stands for. Following it would upload, and later write, files outside the profile. The
// settings and bookmarks cannot be left out: a round without them would read as their removal, so it fails.
func (s *Staged) skipLink(rel, target string) error {
	switch rel {
	case "prefs.js", "places.sqlite", "Preferences", "Bookmarks":
		return fmt.Errorf("%s is a link, which foxsync does not follow: this profile is not synced until the file itself is in the profile again", rel)
	}
	s.skip(rel, target, linkReason)
	s.Deferred[len(s.Deferred)-1].Link = true
	return nil
}

// linked says whether rel is left out because a link stands there or above it.
func (s *Staged) linked(rel string) bool {
	return slices.ContainsFunc(s.Deferred, func(d DeferredFile) bool { return d.Link && (rel == d.Rel || strings.HasPrefix(rel, d.Rel+"/")) })
}

// storagePath is the profile path of one storage file of an add-on's record.
func (s *Staged) storagePath(id, key string) string {
	attrs, rel, _ := strings.Cut(key, "|")
	return "storage/default/moz-extension+++" + s.uuids[id] + attrs + "/" + rel
}

// carryLinked keeps every entry of the base that lies at or below a link, like that of a file that cannot be read. A
// storage unit with a part behind one is taken from the base as a whole.
func (s *Staged) carryLinked(man, base *Manifest) {
	if !slices.ContainsFunc(s.Deferred, func(d DeferredFile) bool { return d.Link }) {
		return
	}
	for rel, e := range base.Files {
		if s.linked(rel) {
			man.Files[rel] = e
		}
	}
	for id, brec := range base.Extensions {
		rec := man.Extensions[id]
		if rec == nil {
			if s.linked("extensions/" + id + ".xpi") {
				if man.Extensions == nil {
					man.Extensions = map[string]*ExtRecord{}
				}
				man.Extensions[id] = brec
				man.ExtSchema = max(man.ExtSchema, base.ExtSchema)
			}
			continue
		}
		units := map[string]bool{}
		for k := range brec.Storage {
			if u := StorageUnit(k); u != "" && s.linked(s.storagePath(id, k)) {
				units[u] = true
			}
		}
		maps.DeleteFunc(rec.Storage, func(k string, _ FileEntry) bool { return units[StorageUnit(k)] })
		for k, e := range brec.Storage {
			if units[StorageUnit(k)] || s.linked(s.storagePath(id, k)) {
				if rec.Storage == nil {
					rec.Storage = map[string]FileEntry{}
				}
				rec.Storage[k] = e
			}
		}
	}
}

// Unstageable is every file that is there but could not be staged (too large, unreadable), with why. Applying a
// snapshot must leave them alone: what they hold is nowhere else (ApplyInput.Unstageable).
func (s *Staged) Unstageable() map[string]string {
	out := map[string]string{}
	for _, d := range s.Deferred {
		if d.Reason != "" {
			out[d.Rel] = d.Reason
		}
	}
	return out
}

// DeferredPaths returns the paths deferred because the browser held them locked (profile-relative,
// slash form), sorted.
func (s *Staged) DeferredPaths() []string {
	var out []string
	for _, d := range s.Deferred {
		if d.Reason == "" {
			out = append(out, d.Rel)
		}
	}
	return out
}

// DeferredFor returns the locked-file deferrals that belong to the given layer target.
func (s *Staged) DeferredFor(target string) []string {
	var out []string
	for _, d := range s.Deferred {
		if d.Target == target && d.Reason == "" {
			out = append(out, d.Rel)
		}
	}
	return out
}

// SkippedFor returns one warning line per file of the layer that was left out of this snapshot (its previous version
// is kept), e.g. "skipped suggest.sqlite: cannot be read (...)" or "skipped big.db: too large to sync (...)".
func (s *Staged) SkippedFor(target string) []string { return s.skippedFor(target, true) }

// UnreadableFor is SkippedFor without the files that are only too large.
func (s *Staged) UnreadableFor(target string) []string { return s.skippedFor(target, false) }

func (s *Staged) skippedFor(target string, tooLargeToo bool) []string {
	var out []string
	for _, d := range s.Deferred {
		if d.Target == target && d.Reason != "" && (tooLargeToo || !d.TooLarge) {
			what := "cannot be read"
			if d.Link {
				what = "not synced"
			} else if d.TooLarge {
				what = "too large to sync"
			}
			out = append(out, fmt.Sprintf("skipped %s: %s (%s)", d.Rel, what, d.Reason))
		}
	}
	return out
}

func (s *Staged) Cleanup() { _ = os.RemoveAll(s.Dir) }

func (s *Staged) warn(f string, a ...any) { s.Warnings = append(s.Warnings, fmt.Sprintf(f, a...)) }

// Copies returns a filter for the files of a walk: whether staging copies this one (not one over the size limit, and
// not an extension cache the policy leaves out).
func Copies(profileDir string, pol *policy.Policy) func(rel string, size int64) bool {
	var cacheUUIDs map[string]string
	if pol.HasExtDBRules() {
		cacheUUIDs = uuidToIDMap(LocalUUIDs(profileDir))
	}
	return func(rel string, size int64) bool {
		return size <= maxFileSize() && (len(cacheUUIDs) == 0 || extStorageExcluded(pol, cacheUUIDs, rel) == nil)
	}
}

// Walk lists the profile's regular files (slash paths) that the policy does not exclude,
// pruning excluded directories. Symlinks are never followed or synced.
//
// The data of password managers is never listed (DESIGN section 61): stage, the file index and the removal of files a
// snapshot does not have go through here.
func Walk(profileDir string, pol *policy.Policy, fn func(rel string, abs string, fi fs.FileInfo, res policy.Result) error) error {
	return walk(profileDir, pol, false, nil, fn)
}

// WalkBackup is Walk with the password managers' data: what the local copy taken before a restore holds. Never use it
// for anything that is uploaded.
func WalkBackup(profileDir string, pol *policy.Policy, fn func(rel string, abs string, fi fs.FileInfo, res policy.Result) error) error {
	return walk(profileDir, pol, true, nil, fn)
}

// walkRoot is the profile folder as a walk starts it: the folder itself may be a link to where the owner keeps it, and
// with the separator it is walked (a walk of the bare link would find nothing: every file "removed").
func walkRoot(profileDir string) string {
	return filepath.Clean(profileDir) + string(filepath.Separator)
}

// link (optional) is told of every link (or socket and the like) that stands where something could be synced.
func walk(profileDir string, pol *policy.Policy, backup bool, link func(rel, target string) error, fn func(rel string, abs string, fi fs.FileInfo, res policy.Result) error) error {
	classify := pol.ClassifyFile
	if backup {
		classify = pol.ClassifyForBackup
	}
	var secret map[string]bool // lower-case UUIDs of the password managers, read when the first storage folder shows up
	root := walkRoot(profileDir)
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // vanished while walking (browser running)
			}
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(profileDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if uuid, ok := extOriginUUID(rel); ok && !backup {
				if secret == nil {
					secret = passwordManagerUUIDs(profileDir)
				}
				if secret[uuid] {
					return filepath.SkipDir
				}
			}
			if pol.PruneDir(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			// never followed: symlinks (lock), junctions, sockets, ...
			if target := pol.Reach(rel); link != nil && target != policy.Exclude {
				return link(rel, target)
			}
			return nil
		}
		res := classify(rel)
		if backup && strings.HasPrefix(rel, dnrDir) && strings.HasSuffix(rel, dnrExt) {
			res = policy.Result{Target: policy.Native} // synced under the add-on's id (dnr.go): kept before a restore writes over it
		}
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
	return StageWith(profileDir, stageRoot, pol, StageOpts{})
}

// StageWith is Stage with options.
func StageWith(profileDir, stageRoot string, pol *policy.Policy, opts StageOpts) (*Staged, error) {
	// The profile folder itself must be readable: a missing or unreadable folder is never "an empty
	// profile" (Walk tolerates files vanishing, which would otherwise hide a missing root).
	if fi, err := os.Stat(profileDir); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", profileDir)
	}
	if err := fsutil.MkdirPrivate(stageRoot); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(stageRoot, "stage-")
	if err != nil {
		return nil, err
	}
	s := &Staged{Dir: dir, Files: map[string]*StagedFile{}, Exts: map[string]*StagedExt{}, Prefs: map[string]prefs.Map{policy.Common: {}, policy.Native: {}},
		rec: map[string]*IndexEntry{}, byRel: map[string]*StagedFile{}}
	t0 := time.Now()
	s.started = t0
	ok := false
	defer func() {
		if !ok {
			s.Cleanup()
		}
	}()

	n := 0
	g := newGroup()   // the copies run side by side
	var mu sync.Mutex // of s.Files, s.byRel, s.Deferred, extFiles and waitLeft
	waitLeft := opts.LiveWait
	if waitLeft <= 0 {
		waitLeft = LiveBusyTotal
	}
	extFiles := map[string]*StagedFile{}
	var uuids map[string]string // extension id -> profile-local uuid
	// PF-3: extension databases the policy leaves out (caches the extension rebuilds itself) are never
	// read, staged or listed; prefs.js is read ahead of the walk because the storage folders are named by UUID.
	var cacheUUIDs map[string]string
	if pol.HasExtDBRules() {
		cacheUUIDs = uuidToIDMap(LocalUUIDs(profileDir))
	}
	link := func(rel, target string) error {
		if len(cacheUUIDs) > 0 && extStorageExcluded(pol, cacheUUIDs, rel) != nil {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		return s.skipLink(rel, target)
	}
	err = walk(profileDir, pol, false, link, func(rel, abs string, fi fs.FileInfo, res policy.Result) error {
		if err := opts.ended(); err != nil {
			return err
		}
		if len(cacheUUIDs) > 0 && extStorageExcluded(pol, cacheUUIDs, rel) != nil {
			return nil
		}
		if fi.Size() > maxFileSize() {
			mu.Lock()
			defer mu.Unlock()
			s.skipTooLarge(rel, res.Target)
			return nil
		}
		sig, sigOK := fileSig(abs, fi)
		rec := &IndexEntry{Sig: sig, Unsafe: !sigOK || racy(fi, t0)}
		s.rec[rel] = rec
		if res.Handler == "prefs" && rel == "prefs.js" {
			b, err := readSteady(abs)
			if err != nil {
				return err
			}
			m, skipped, err := prefs.Parse(b)
			if err != nil {
				return err
			}
			if skipped > 0 {
				s.keepPrefs = true
				s.warn("prefs.js: %d statement(s) could not be parsed and were ignored", skipped)
			}
			if raw, ok := m["extensions.webextensions.uuids"].(string); ok {
				_ = json.Unmarshal([]byte(raw), &uuids)
			}
			for name, v := range m {
				target := pol.ClassifyPref(name)
				if policy.SeedPref(name) {
					target = policy.Common
				}
				switch target {
				case policy.Common:
					s.Prefs[policy.Common][name] = v
				case policy.Native:
					s.Prefs[policy.Native][name] = v
				default:
					s.LeftPrefs++
				}
			}
			return nil
		}
		mode := fi.Mode().Perm()
		isDB := policy.IsSQLiteName(rel)
		_, below, extStorage := splitExtStorageRel(rel)
		if isDB && (lateTimes && opts.Live || hasSideFiles(abs)) {
			rec.Unsafe = true
		}
		if e, ok := opts.Index.reusable(rel, res, sig, rec.Unsafe); ok {
			sf := &StagedFile{Mode: mode, MTime: fi.ModTime().Unix(), Size: e.StagedSize, Target: res.Target, Handler: res.Handler, Reused: true, Plain: e.Plain, Chunks: e.Chunks, Lens: e.Lens}
			if sf.Chunks == nil {
				sf.Chunks = []string{}
			}
			if e.Plain {
				sf.SrcPath = abs
			}
			mu.Lock()
			defer mu.Unlock()
			s.byRel[rel] = sf
			if divertToExt(rel, res) {
				extFiles[rel] = sf
			} else {
				s.Files[rel] = sf
			}
			return nil
		}
		n++
		dst := filepath.Join(dir, fmt.Sprintf("f%06d", n))
		inOne := false // a database is read in one transaction
		copyIt := func() error {
			plain := false
			Stats.Copied.Add(1)
			// One unreadable file must not fail the whole profile: leave it out (the base entry is carried,
			// like a locked file) and report it. Errors that make the snapshot untrustworthy stay fatal.
			fail := func(err error) error {
				if !skippableFile(rel, res, err) {
					return err
				}
				_ = os.Remove(dst)
				mu.Lock()
				defer mu.Unlock()
				delete(s.byRel, rel)
				s.Deferred = append(s.Deferred, DeferredFile{Rel: rel, Target: res.Target, Reason: oneLineReason(err)})
				return nil
			}
			hold := func() {
				mu.Lock()
				defer mu.Unlock()
				s.Deferred = append(s.Deferred, DeferredFile{Rel: rel, Target: res.Target})
			}
			switch {
			case isDB && isSQLiteFile(abs):
				inOne = true
				if !opts.Live {
					// PF-14: with the browser closed and no -wal/-journal/-shm the main file is
					// self-consistent; the profile itself is only read once, by a raw copy. The copy is then written in the same
					// canonical form a live backup has: a raw copy differs from it, and from itself after the browser
					// merely opened the file, which made unchanged databases look changed on every computer.
					if sigOK && !hasSideFiles(abs) && rawCopyClosedDB(abs, dst, sig) {
						canon := dst + ".canon"
						if err := places.Backup(dst, canon); err != nil {
							plain = true // e.g. a collation only the browser has: the raw bytes are the best there is
							break
						}
						if err := fsutil.Rename(canon, dst); err != nil {
							return err
						}
						break
					}
					if opts.ReadOnly {
						held, err := backupFromCopy(abs, dst, false)
						if err != nil {
							return fail(err)
						}
						if held {
							hold()
							return nil
						}
						break
					}
					if err := places.Backup(abs, dst); err != nil {
						return fail(err)
					}
					break
				}
				if opts.ReadOnly {
					held, err := backupFromCopy(abs, dst, true)
					if err != nil {
						return fail(err)
					}
					if held {
						hold()
						return nil
					}
					break
				}
				mu.Lock()
				wait := min(LiveBusyEach, waitLeft)
				mu.Unlock()
				t0 := time.Now()
				err := places.BackupWait(abs, dst, wait)
				if err != nil {
					if !places.IsBusy(err) {
						return fail(err)
					}
					// The browser holds this database locked (exclusive locking mode). Never copy it raw:
					// leave it out; the manifest keeps the base snapshot's entry.
					mu.Lock()
					waitLeft = max(0, waitLeft-time.Since(t0))
					mu.Unlock()
					hold()
					return nil
				}
			case res.Handler == "extensions" && strings.HasSuffix(rel, ".json"):
				b, err := os.ReadFile(abs)
				if err != nil {
					return fail(srcError{err})
				}
				b = tokenisePaths(b, profileDir)
				if err := os.WriteFile(dst, b, 0o600); err != nil {
					return err
				}
			case extStorage && isOriginMeta(below):
				b, err := os.ReadFile(abs)
				if err != nil {
					return fail(srcError{err})
				}
				if err := os.WriteFile(dst, neutraliseMeta(b), 0o600); err != nil {
					return err
				}
			default:
				if err := copyFile(abs, dst); err != nil {
					return fail(err)
				}
				plain = true
			}
			var timed []places.PermKey
			stripped := false
			if rel == "permissions.sqlite" {
				stripped, timed = places.StripOwnPerms(dst)
			}
			if stripped {
				// this computer's own rows are not synced; the copy gets its canonical form again
				canon := dst + ".canon"
				if err := places.Backup(dst, canon); err != nil {
					return fail(err)
				}
				if err := fsutil.Rename(canon, dst); err != nil {
					return err
				}
				plain = false
			}
			if extStorage && isDB && !plain {
				if err := NeutraliseOrigin(dst); err != nil {
					return fail(err)
				}
			}
			st, err := os.Stat(dst)
			if err != nil {
				return err
			}
			// A file that changed while it was being staged is not trusted next time.
			if fi2, err := os.Lstat(abs); err != nil {
				rec.Unsafe = true
			} else if sig2, ok := fileSig(abs, fi2); !ok || sig2 != sig {
				rec.Unsafe = true
			}
			sf := &StagedFile{StagePath: dst, Mode: fi.Mode().Perm(), MTime: fi.ModTime().Unix(), Size: st.Size(), Target: res.Target, Handler: res.Handler, Plain: plain, Permissions: rel == "permissions.sqlite", Timed: timed}
			mu.Lock()
			defer mu.Unlock()
			s.byRel[rel] = sf
			if divertToExt(rel, res) {
				extFiles[rel] = sf // becomes part of an ExtRecord below
				return nil
			}
			s.Files[rel] = sf
			return nil
		}
		g.do(func() error {
			for try := 1; ; try++ {
				err := copyIt()
				if err != nil || inOne {
					return err
				}
				now, changed := settled(abs, fi)
				if !changed {
					return nil
				}
				// Half of what the browser is writing is no version of the file, and an empty copy would be sent as "gone"
				// (DESIGN section 79): once more, from what is there now. Nothing of this try stays.
				_ = os.Remove(dst)
				mu.Lock()
				delete(s.byRel, rel)
				delete(s.Files, rel)
				delete(extFiles, rel)
				s.Deferred = slices.DeleteFunc(s.Deferred, func(d DeferredFile) bool { return d.Rel == rel })
				mu.Unlock()
				if try == steadyTries {
					// left out like an unreadable file: the base's entry is carried, and the next round reads it again
					rec.Unsafe = true
					if !skippableFile(rel, res, srcError{errBeingWritten}) {
						return fmt.Errorf("%s: %w", rel, errBeingWritten)
					}
					mu.Lock()
					defer mu.Unlock()
					s.Deferred = append(s.Deferred, DeferredFile{Rel: rel, Target: res.Target, Reason: errBeingWritten.Error()})
					return nil
				}
				fi = now
				sig, _ = fileSig(abs, fi)
				rec.Sig, rec.Unsafe = sig, true
			}
		})
		return g.failed()
	})
	if werr := g.wait(); err == nil {
		err = werr
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(s.Deferred, func(i, j int) bool { return s.Deferred[i].Rel < s.Deferred[j].Rel })
	if err := s.olderStorage(profileDir, extFiles); err != nil {
		return nil, err
	}
	s.uuids = uuids
	s.assembleExts(extFiles, uuids, pol, opts)
	s.mapDeferredExt(uuids)
	if err := s.stageRules(profileDir, uuids); err != nil {
		return nil, err
	}
	if f, has := s.Files["places.sqlite"]; has && f.Reused {
		s.Bookmarks = opts.Index.Bookmarks
	} else if has {
		tree, err := places.Extract(f.StagePath)
		if err != nil {
			return nil, err
		}
		s.Bookmarks = tree
	}
	ok = true
	return s, nil
}

// Rewrite replaces the staged content of rel by what fn makes of it; fn returning nil leaves it as it is. Such a
// file is never taken from the file index again: its staged content is not the file's.
func (s *Staged) Rewrite(rel string, fn func([]byte) ([]byte, error)) error {
	f := s.Files[rel]
	if f == nil || f.readPath() == "" {
		return nil
	}
	b, err := os.ReadFile(f.readPath())
	if err != nil {
		return err
	}
	out, err := fn(b)
	if err != nil || out == nil {
		return err
	}
	p := filepath.Join(s.Dir, "rewritten-"+strings.ReplaceAll(rel, "/", "-"))
	if err := os.WriteFile(p, out, 0o600); err != nil {
		return err
	}
	f.StagePath, f.SrcPath, f.Size, f.Reused, f.Plain = p, "", int64(len(out)), false, false
	if r := s.rec[rel]; r != nil {
		r.NoReuse = true
	}
	return nil
}

// readPath is where the file's bytes can be read now: the staged copy, or the live source of a
// reused file.
func (f *StagedFile) readPath() string {
	if f.StagePath != "" {
		return f.StagePath
	}
	return f.SrcPath
}

// divertToExt: files that belong to an extension record rather than the plain file map.
func divertToExt(rel string, res policy.Result) bool {
	switch {
	case rel == "extensions.json":
		return true
	case strings.HasPrefix(rel, "extensions/") && strings.HasSuffix(rel, ".xpi") && strings.Count(rel, "/") == 1:
		return true
	case strings.HasPrefix(rel, "storage/default/moz-extension+++"):
		return true
	}
	return false
}

// ExtTarget decides the layer of an extension: the policy's ext: rule first, then the manifest's
// Gecko range against every known platform version (an unreadable manifest keeps it common).
func ExtTarget(pol *policy.Policy, id, xpiPath string, platform map[string]string) string {
	r := pol.ClassifyExt(id)
	if r.Target != policy.Common {
		return r.Target
	}
	if xpiPath == "" {
		return policy.Common
	}
	rng, err := extcompat.ReadRange(xpiPath)
	if err != nil {
		return policy.Common
	}
	for _, v := range platform {
		if !rng.Compatible(v) {
			return policy.Native
		}
	}
	return policy.Common
}

func (s *Staged) assembleExts(files map[string]*StagedFile, uuids map[string]string, pol *policy.Policy, opts StageOpts) {
	ej := files["extensions.json"]
	if ej == nil && !s.linked("extensions.json") {
		// Either it was left out (too large, unreadable), which CarryDeferred sees, or it is not there. A list that is
		// missing while packages are installed says nothing about what was removed, so the base's extensions are kept.
		for rel := range files {
			if strings.HasPrefix(rel, "extensions/") && strings.HasSuffix(rel, ".xpi") {
				s.keepExts = true
				s.warn("extensions.json is missing; add-ons are not synced this round")
				break
			}
		}
		return
	}
	if ej == nil {
		s.keepExts = true // a link: listed as left out
		return
	}
	b, err := os.ReadFile(ej.StagePath)
	if err != nil {
		s.keepExts = true
		s.warn("extensions.json: %v", err)
		return
	}
	var doc struct {
		Schema int                          `json:"schemaVersion"`
		Addons []map[string]json.RawMessage `json:"addons"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		s.keepExts = true
		s.warn("extensions.json could not be parsed; add-ons are not synced this round")
		return
	}
	s.ExtSchema = doc.Schema
	uuidToID := map[string]string{}
	for id, u := range uuids {
		uuidToID[u] = id
	}
	for _, a := range doc.Addons {
		var id, loc string
		if json.Unmarshal(a["id"], &id) != nil || json.Unmarshal(a["location"], &loc) != nil || loc != "app-profile" {
			continue // built-in, system and temporary add-ons are not ours
		}
		if !ValidExtID(id) {
			s.warn("add-on with an unusable id skipped")
			continue
		}
		xpi := files["extensions/"+id+".xpi"]
		if xpi == nil {
			if s.keepExt == nil {
				s.keepExt = map[string]bool{}
			}
			s.keepExt[id] = true // it is installed: what was synced of it stays
			s.Notes = append(s.Notes, fmt.Sprintf("add-on %s has no extensions/%s.xpi (unpacked or sideloaded); not synced", id, id))
			continue
		}
		ent := map[string]json.RawMessage{}
		for k, v := range a {
			var c bytes.Buffer
			if json.Compact(&c, v) == nil {
				ent[k] = json.RawMessage(c.Bytes())
			}
		}
		if pol.ClassifyExt(id).Target == policy.Exclude {
			continue
		}
		s.Exts[id] = &StagedExt{Entry: ent, XPI: xpi, Storage: map[string]*StagedFile{}, Target: ExtTarget(pol, id, xpi.readPath(), opts.Platform)}
	}
	for rel, f := range files {
		if !strings.HasPrefix(rel, "storage/default/moz-extension+++") {
			continue
		}
		parts := strings.SplitN(strings.TrimPrefix(rel, "storage/default/"), "/", 2)
		if len(parts) != 2 {
			continue
		}
		uuid, attrs, _ := strings.Cut(strings.TrimPrefix(parts[0], "moz-extension+++"), "^")
		if attrs != "" {
			attrs = "^" + attrs
		}
		// Only storage whose owner is known goes into a record; a UUID that prefs.js does not name is not synced, and a
		// password manager's never is (the id decides here: prefs.js may have changed since the walk read it).
		if ext := s.Exts[uuidToID[uuid]]; ext != nil && !policy.IsPasswordManager(uuidToID[uuid]) {
			ext.Storage[attrs+"|"+parts[1]] = f
		}
	}
}

// mapDeferredExt files deferred extension storage under its extension id (like assembleExts does
// for staged files), so CarryDeferred can find the base entry.
func (s *Staged) mapDeferredExt(uuids map[string]string) {
	uuidToID := map[string]string{}
	for id, u := range uuids {
		uuidToID[u] = id
	}
	for _, d := range s.Deferred {
		if !strings.HasPrefix(d.Rel, "storage/default/moz-extension+++") {
			continue
		}
		parts := strings.SplitN(strings.TrimPrefix(d.Rel, "storage/default/"), "/", 2)
		if len(parts) != 2 {
			continue
		}
		uuid, attrs, _ := strings.Cut(strings.TrimPrefix(parts[0], "moz-extension+++"), "^")
		if attrs != "" {
			attrs = "^" + attrs
		}
		if id := uuidToID[uuid]; id != "" && !policy.IsPasswordManager(id) {
			if s.deferredExt == nil {
				s.deferredExt = map[string][]string{}
			}
			s.deferredExt[id] = append(s.deferredExt[id], attrs+"|"+parts[1])
		}
	}
}

// Unsynced says that the policy leaves this file out. An older version may have put it into a snapshot: it is not
// listed any more, never applied, and the copy on this computer stays (DESIGN section 72).
func Unsynced(pol *policy.Policy, rel string) bool {
	return pol != nil && !policy.BrowserOwnFile(rel) && !policy.PasswordManagerPath(rel) && pol.ClassifyFile(rel).Target == policy.Exclude
}

// CarryDeferred makes the layer manifest man keep, for every file the browser held locked during
// the live snapshot, the entry of the base snapshot unchanged (same chunk ids, nothing re-uploads).
// A deferred file the base does not have is simply absent: no base entry means other devices see
// neither an add nor a delete, and a later push (once the lock is gone) adds it. An absent path is
// otherwise a deletion, which is why the base entry must be carried and never dropped.
func (s *Staged) CarryDeferred(man, base *Manifest, target string) {
	s.carryDeferredUnits(man, base)
	if base == nil {
		return
	}
	// files that stopped syncing (DESIGN section 63) stay in the snapshot: absent, they are a deletion for older versions
	for rel, e := range base.Files {
		if policy.BrowserOwnFile(rel) && !strings.HasPrefix(rel, dnrDir) {
			man.Files[rel] = e
		}
	}
	for id, brec := range base.Extensions {
		rec := man.Extensions[id]
		if rec == nil {
			continue
		}
		for k, e := range brec.Storage {
			if _, below, _ := strings.Cut(k, "|"); policy.LocalExtStorage(below) {
				if rec.Storage == nil {
					rec.Storage = map[string]FileEntry{}
				}
				rec.Storage[k] = e
			}
		}
	}
	keepPrefs, keepExts := s.keepPrefs, s.keepExts
	for _, d := range s.Deferred {
		switch d.Rel {
		case "prefs.js", "Preferences": // settings of both layers come from this one file
			keepPrefs = true
		case "extensions.json":
			keepExts = true
		case "Bookmarks", "places.sqlite": // the bookmarks are read from this file
			if target == policy.Common && man.Bookmarks == nil {
				man.Bookmarks = base.Bookmarks
			}
		}
	}
	if keepPrefs && len(base.Prefs) > 0 {
		all := maps.Clone(base.Prefs)
		maps.Copy(all, man.Prefs) // what could be read wins
		man.Prefs = all
	}
	for id, rec := range base.Extensions {
		if (keepExts || s.keepExt[id]) && man.Extensions[id] == nil {
			if man.Extensions == nil {
				man.Extensions = map[string]*ExtRecord{}
			}
			man.Extensions[id] = rec
			if man.ExtSchema == 0 {
				man.ExtSchema = base.ExtSchema
			}
		}
	}
	s.carryRules(man, base)
	s.carryLinked(man, base)
	for _, d := range s.Deferred {
		if d.Target != target {
			continue
		}
		if d.Rel == "places.sqlite" && man.Bookmarks == nil {
			man.Bookmarks = base.Bookmarks // bookmarks are extracted from the staged places.sqlite
		}
		if divertToExt(d.Rel, policy.Result{Target: d.Target}) {
			continue // extension files: below
		}
		if be, ok := base.Files[d.Rel]; ok {
			man.Files[d.Rel] = be
		}
	}
}

// rawCopyClosedDB copies a SQLite file byte for byte when it is demonstrably quiet: no side files
// before and after the copy and an unchanged signature. false = use VACUUM INTO instead.
func rawCopyClosedDB(abs, dst string, sig FileSig) bool {
	if _, ok := sigOf2(abs); !ok {
		return false
	}
	if err := copyFile(abs, dst); err != nil {
		_ = os.Remove(dst)
		return false
	}
	if s2, ok := sigOf2(abs); !ok || s2 != sig || hasSideFiles(abs) {
		_ = os.Remove(dst)
		return false
	}
	return true
}

// SigOfPath is the cheap fingerprint of the file at abs (false when it is not a regular file or cannot be read).
func SigOfPath(abs string) (FileSig, bool) { return sigOf2(abs) }

func sigOf2(abs string) (FileSig, bool) {
	fi, err := os.Lstat(abs)
	if err != nil {
		return FileSig{}, false
	}
	return fileSig(abs, fi)
}

// reusable says whether the index lets rel skip copying and hashing.
func (idx *FileIndex) reusable(rel string, res policy.Result, sig FileSig, unsafe bool) (IndexEntry, bool) {
	if idx == nil || unsafe {
		return IndexEntry{}, false
	}
	e, ok := idx.Files[rel]
	if !ok || !e.Hashed || e.Unsafe || e.Sig != sig {
		return IndexEntry{}, false
	}
	// These are always processed: prefs.js is parsed, extensions.json rewritten and read for the
	// extension records, places.sqlite feeds the bookmark extraction (unless the index kept them).
	if rel == "prefs.js" || rel == "extensions.json" || (rel == "places.sqlite" && idx.Bookmarks == nil) || (res.Handler == "extensions" && strings.HasSuffix(rel, ".json")) {
		return IndexEntry{}, false
	}
	if strings.HasSuffix(rel, ".xpi") && !e.Plain {
		return IndexEntry{}, false
	}
	return e, true
}

// srcReader tags read errors of the source file (not of the destination) as srcError.
type srcReader struct{ r io.Reader }

func (s *srcReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && err != io.EOF {
		err = srcError{err}
	}
	return n, err
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return srcError{err}
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, &srcReader{in}); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// ChunkRef locates one content chunk inside a staged file.
type ChunkRef struct {
	ID   string
	Path string // "" = the bytes are not on disk (a reused SQLite chunk): upload needs a fresh stage
	Off  int64
	Len  int
	// Reused: the id came from the file index, not from hashing a fresh copy. Path (if any) is the
	// live file, so the bytes must be verified against ID before use.
	Reused bool
}

// Read returns the chunk's plaintext.
func (c ChunkRef) Read() ([]byte, error) {
	if c.Path == "" {
		return nil, errors.New("chunk bytes are not staged")
	}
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
	m := &Manifest{V: VersionFor(s.Fam), Fam: s.Fam, Layer: layer, Files: map[string]FileEntry{}}
	if len(s.Prefs[target]) > 0 {
		m.Prefs = map[string]any(s.Prefs[target])
	}
	if target == policy.Common && s.Bookmarks != nil {
		m.Bookmarks = s.Bookmarks
	}
	var refs []ChunkRef
	seen := map[string]bool{}
	chunk := func(rel string, f *StagedFile) (FileEntry, error) {
		if f.Reused {
			entry := FileEntry{Mode: uint32(f.Mode), MTime: f.MTime, Size: f.Size, Chunks: append([]string{}, f.Chunks...)}
			if len(f.Lens) != len(f.Chunks) {
				return FileEntry{}, fmt.Errorf("file index is inconsistent for %s", rel)
			}
			var off int64
			for i, id := range f.Chunks {
				n := f.Lens[i]
				if n <= 0 || n > cdc.MaxSize {
					return FileEntry{}, fmt.Errorf("file index is inconsistent for %s", rel)
				}
				if !seen[id] {
					seen[id] = true
					refs = append(refs, ChunkRef{ID: id, Path: f.SrcPath, Off: off, Len: n, Reused: true})
				}
				off += int64(n)
			}
			if off != f.Size {
				return FileEntry{}, fmt.Errorf("file index is inconsistent for %s", rel)
			}
			return entry, nil
		}
		entry := FileEntry{Mode: uint32(f.Mode), MTime: f.MTime, Size: f.Size, Chunks: append([]string{}, f.Chunks...)}
		var off int64
		for i, id := range f.Chunks {
			if !seen[id] {
				seen[id] = true
				refs = append(refs, ChunkRef{ID: id, Path: f.StagePath, Off: off, Len: f.Lens[i]})
			}
			off += int64(f.Lens[i])
		}
		return entry, nil
	}
	fresh := map[string]*StagedFile{}
	add := func(rel string, f *StagedFile) {
		if f != nil && !f.Reused {
			fresh[rel] = f
		}
	}
	for rel, f := range s.Files {
		if f.Target == target {
			add(rel, f)
		}
	}
	for id, x := range s.Exts {
		if x.Target == target {
			add(id+".xpi", x.XPI)
			for k, f := range x.Storage {
				add(id+"/"+k, f)
			}
		}
	}
	if err := hashAll(fresh, keys); err != nil {
		return nil, nil, err
	}
	for rel, f := range s.Files {
		if f.Target != target {
			continue
		}
		e, err := chunk(rel, f)
		if err != nil {
			return nil, nil, err
		}
		m.Files[rel] = e
	}
	for id, x := range s.Exts {
		if x.Target != target {
			continue
		}
		rec := &ExtRecord{Entry: x.Entry}
		if x.XPI != nil {
			e, err := chunk(id+".xpi", x.XPI)
			if err != nil {
				return nil, nil, err
			}
			rec.XPI = &e
		}
		if len(x.Storage) > 0 {
			rec.Storage = map[string]FileEntry{}
		}
		for k, f := range x.Storage {
			e, err := chunk(id+"/"+k, f)
			if err != nil {
				return nil, nil, err
			}
			rec.Storage[k] = e
		}
		if m.Extensions == nil {
			m.Extensions = map[string]*ExtRecord{}
		}
		m.Extensions[id] = rec
		m.ExtSchema = s.ExtSchema
	}
	return m, refs, nil
}
