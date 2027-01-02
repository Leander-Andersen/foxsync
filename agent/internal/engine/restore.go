package engine

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/diag"
	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

func dirExists(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

func inUse(p string) (bool, string) { return discover.InUse(p) }

// ErrInUse is returned when a profile is open in a browser.
type ErrInUse struct{ Why string }

func (e *ErrInUse) Error() string {
	return "the profile is in use (" + e.Why + "); close the browser and try again"
}

type RestoreOpts struct {
	Snapshot string   // restore this snapshot (its layer) instead of the head
	Layers   []string // limit to these layers; empty = both
	// seen: what the push before this apply read. The apply is refused (ErrChanged) when the profile is no longer that.
	// nil = the owner asked for the synced version, whatever is on the disk.
	seen *seenProfile
	// backedUp: tests only; runs between the backup and the second look at the profile.
	backedUp func()
	// written: tests only; runs right after the picture of what foxsync left behind.
	written func()
}

// ErrChanged is returned when the browser wrote to the profile after a sync had read it: applying now would write over
// data that is in no snapshot. The next round reads it first.
type ErrChanged struct{ File string }

func (e *ErrChanged) Error() string {
	return "the profile changed while it was being synced (" + e.File + ")"
}

// mayApply says whether the profile can be written now: closed, and still what the push read.
func (e *Engine) mayApply(m state.Mapping, seen *seenProfile) error {
	if in, why := inUse(m.Path); in {
		return &ErrInUse{Why: why}
	}
	if seen == nil {
		return nil
	}
	if len(seen.locked) > 0 {
		return &ErrChanged{File: seen.locked[0]}
	}
	now, err := snapshot.TakeSeen(m.Path, e.Pol, isChromium(m))
	if err != nil {
		return err
	}
	if f := seen.files.Changed(now); f != "" {
		return &ErrChanged{File: f}
	}
	return nil
}

type RestoreResult struct {
	Backup  string
	Applied map[string]string // layer -> snapshot id
	Apply   *snapshot.ApplyResult
	// seen: the profile as foxsync left it, taken right after its own last write; nil when it could not be taken.
	seen *seenProfile
}

// RestoreProfile makes the local profile match the remote head (or a chosen snapshot):
// refuse if in use, back up first, then materialise common + native.
func (e *Engine) RestoreProfile(ctx context.Context, m state.Mapping, o RestoreOpts) (*RestoreResult, error) {
	start := time.Now()
	ctx = e.diagBegin(ctx, m)
	res, err := e.restoreProfile(ctx, m, o)
	e.diagDone(ctx, diag.StepApply, m, start, err, nil, false)
	return res, err
}

func (e *Engine) restoreProfile(ctx context.Context, m state.Mapping, o RestoreOpts) (*RestoreResult, error) {
	start := time.Now()
	ctx, unlock, lerr := e.lockProfile(ctx, m)
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	e, kerr := e.scoped(ctx, m.LogicalID)
	if kerr != nil {
		return nil, kerr
	}
	if !dirExists(m.Path) {
		return nil, fmt.Errorf("profile directory %s does not exist", m.Path)
	}
	if in, why := inUse(m.Path); in {
		return nil, &ErrInUse{Why: why}
	}
	want := map[string]bool{}
	for _, l := range o.Layers {
		want[l] = true
	}
	override := map[string]string{}
	if o.Snapshot != "" {
		if !api.ValidULID(o.Snapshot) {
			return nil, errors.New("invalid snapshot id")
		}
		s, err := e.API.GetSnapshot(ctx, o.Snapshot)
		if err != nil {
			return nil, err
		}
		if s.ProfileID != m.LogicalID {
			return nil, errors.New("that snapshot belongs to a different logical profile")
		}
		override[s.Layer] = s.ID
		if len(want) == 0 {
			want[s.Layer] = true
		}
	}
	layers := map[string]*snapshot.Manifest{}
	applied := map[string]string{}
	head := e.headsAhead(ctx, m)
	for _, l := range layersOf(m) {
		if len(want) > 0 && !want[l.Name] {
			continue
		}
		sid := override[l.Name]
		if sid == "" {
			var err error
			if sid, err = head(l.Name); err != nil {
				return nil, err
			}
		}
		if sid == "" {
			continue // empty layer: nothing to apply, local files of that layer stay
		}
		var man *snapshot.Manifest
		var err error
		if override[l.Name] == "" {
			sid, man, _, err = e.fetchHead(ctx, m.LogicalID, l.Name, sid)
		} else {
			man, _, err = e.fetchLayer(ctx, m.LogicalID, l.Name, sid, false) // a snapshot the owner chose may be older than the head
		}
		if err != nil {
			return nil, fmt.Errorf("layer %s: %w", l.Name, err)
		}
		if err := checkManifestFamily(m, man, l.Name); err != nil {
			return nil, err
		}
		layers[l.Target] = man
		applied[l.Name] = sid
	}
	if len(layers) == 0 {
		return nil, errors.New("nothing to restore: the selected layers have no snapshots")
	}
	if err := e.mayApply(m, o.seen); err != nil {
		return nil, err
	}
	if err := e.identifyContainers(ctx, m); err != nil {
		return nil, err
	}
	// The file index describes the files as they are now. It is dropped (the files change under it), but this restore
	// still uses it: files whose stat signature still matches need not be copied and hashed again (PF-8).
	idx := e.loadIndex(m)
	e.St.DropIndex(m.Key())
	// what cannot be staged now is in no snapshot and no backup-free place: the apply must leave it alone
	var before *snapshot.Staged
	var unstageable map[string]string
	if err := e.St.MkdirData(e.St.TmpDir()); err == nil {
		if before, err = e.stage(m, idx); err != nil {
			e.warnf("could not look at %s before the restore, so only files over the size limit are left alone: %v", m.Path, err)
		} else {
			defer before.Cleanup()
			unstageable = before.Unstageable()
		}
	}
	// everything the end needs from the server, before the first write
	olds, err := e.basesBefore(ctx, m, applied)
	if err != nil {
		return nil, err
	}
	var common *snapshot.Manifest // what this computer's containers were last synced with
	if layers[policy.Common] != nil {
		if common, err = e.syncedBefore(ctx, m, policy.Common); err != nil {
			return nil, err
		}
	}
	heads := map[string]string{} // of the layers that get an older version
	for layer := range override {
		if heads[layer], err = e.API.Head(ctx, m.LogicalID, layer); err != nil {
			return nil, fmt.Errorf("could not read the remote head, nothing was changed: %w", err)
		}
	}
	var own *places.Tree // the bookmarks to write when the layers do not say them (all)
	if cm := layers[policy.Common]; isChromium(m) {
	} else if cm != nil {
		own = cm.Bookmarks
	} else if writesPlaces(layers) {
		own = e.baseBookmarks(ctx, m)
	}
	synced := own
	if own, err = e.withOwnBookmarks(m, own); err != nil {
		return nil, fmt.Errorf("the bookmarks added in %s meanwhile could not be read, so nothing was changed: %w", m.Path, err)
	}
	have := e.haveNow(m, o, before, applied)
	pre := e.unchangedLayers(ctx, m, applied, before)
	same := func(layers map[string]*snapshot.Manifest) *snapshot.Same {
		if have == nil {
			return nil
		}
		return snapshot.SameFiles(m.Path, layers, have, own)
	}
	_, withCommon := layers[policy.Common]
	untouched := same(layers)
	backup, err := e.backupProfile(m, func(rel string) bool { return !untouched.LeftAlone(rel, withCommon) })
	if err != nil {
		return nil, fmt.Errorf("backup failed, nothing was changed: %w", err)
	}
	if o.backedUp != nil {
		o.backedUp()
	}
	// again right before touching anything: the copy above can take seconds
	if err := e.mayApply(m, o.seen); err != nil {
		_ = os.Remove(backup) // nothing was changed, so this copy says nothing the profile does not
		return nil, err
	}
	// the snapshot in this profile's own container numbers; cookies and site data stay where they are
	containers, err := e.applyContainers(ctx, m, layers, common)
	if err != nil {
		return nil, fmt.Errorf("restore failed part-way (backup: %s): %w", backup, err)
	}
	for rel, why := range containers.keep {
		if unstageable == nil {
			unstageable = map[string]string{}
		}
		unstageable[rel] = why
	}
	// only now: a refused apply must not have pushed an older copy out
	e.rotateBackups(m.LogicalID, keptBackups)
	materialise := snapshot.Materialise
	if isChromium(m) {
		materialise = snapshot.MaterialiseChromium
	}
	alone := same(containers.layers)
	if err := e.backupRest(m, untouched, alone, withCommon); err != nil {
		return nil, fmt.Errorf("backup failed, nothing was changed but the list of containers: %w", err)
	}
	writing := time.Now()
	if isChromium(m) {
		bases := map[string]*snapshot.Manifest{}
		for _, l := range layersOf(m) {
			if bases[l.Target], err = e.syncedBefore(ctx, m, l.Name); err != nil {
				return nil, err
			}
		}
		containers.layers = snapshot.ShareIn(m.Family, containers.layers, bases)
	}
	res, err := materialise(snapshot.ApplyInput{
		Same:      alone,
		Bookmarks: own, BookmarksLate: func() { e.setBookmarksPending(m, true) },
		ProfileDir: m.Path, Pol: e.Pol, Layers: containers.layers, Platform: e.PlatformVersions(),
		Blob: func(id string) ([]byte, error) {
			if b, ok := containers.blobs[id]; ok {
				return b, nil
			}
			return e.blob(ctx, id)
		},
		Unchanged: unchangedOnDisk(m.Path, idx), Unstageable: unstageable,
	})
	if err != nil {
		return nil, fmt.Errorf("restore failed part-way (backup: %s): %w", backup, err)
	}
	if isChromium(m) {
		defer e.noteAligned(m)
	}
	diagWritten(ctx, start, time.Since(writing), layers, res)
	if isChromium(m) {
		if err := e.noteVisits(m, filepath.Join(m.Path, "History")); err != nil {
			e.warnf("the record of this profile's visits could not be kept: %v", err)
		}
	}
	if cm := layers[policy.Common]; cm != nil && isChromium(m) {
		e.noteShared(m, cm)
		e.noteHistory(m, cm)
	}
	if cm := layers[policy.Common]; cm != nil && !isChromium(m) {
		e.applyLook(m, cm.Look) // theme now, picker row now or once the browser is closed (section 45)
	}
	if _, ok := layers[policy.Common]; ok && !isChromium(m) {
		// bookmarks that could not be written must not be taken for "deleted" by the next push (see pushLayer)
		e.setBookmarksPending(m, res.BookmarksPending)
	}
	if layers[policy.Common] == nil && own != nil && res.BookmarksPending {
		e.setBookmarksPending(m, true)
	}
	// foxsync's last write is done: whatever differs from this picture later was written by somebody else
	var leftBehind *seenProfile
	if now, err := snapshot.TakeSeen(m.Path, e.Pol, isChromium(m)); err == nil {
		leftBehind = &seenProfile{files: now}
	}
	if o.written != nil {
		o.written()
	}
	for _, f := range res.Kept {
		e.warnf("%s: kept %s as it is, the synced version was not written over it", m.Path, f)
	}
	// Restoring an OLD snapshot is a revert: the profile now holds old content, and the base is the
	// current remote head, so the next push commits the old content on top of the head (a normal
	// fast-forward, never a 409). No "applied" fingerprint is recorded for those layers, so the
	// profile reads as locally changed relative to the head.
	// before any base moves: what was kept is still only as new as the base it had
	if err := e.noteApplied(m, applied, layers, olds, res); err != nil {
		return nil, fmt.Errorf("restored, but %w", err)
	}
	fingerprint := map[string]string{}
	for layer, sid := range applied {
		base := sid
		if override[layer] != "" {
			head := heads[layer]
			if head != "" {
				base = head
			}
			if base != sid {
				_ = e.St.SetApplied(m.Key(), layer, "", "")
				_ = e.St.SetPulled(m.Key(), layer, head)
				if err := e.St.SetBase(m.Key(), layer, base); err != nil {
					return nil, err
				}
				continue
			}
		}
		fingerprint[layer] = sid
		if err := e.St.SetBase(m.Key(), layer, base); err != nil {
			return nil, err
		}
		_ = e.St.SetPulled(m.Key(), layer, base)
	}
	if containers.kept > 0 {
		delete(fingerprint, policy.Common) // this computer has containers the snapshot lacks: the next push sends them
	}
	if own != synced {
		delete(fingerprint, policy.Common) // the same for bookmarks
		delete(pre, policy.Common)
	}
	e.recordApplied(ctx, m, fingerprint, layers, pre, idx, leftBehind)
	_ = e.St.SetTime("apply", m.Key(), time.Now().UnixMilli())
	return &RestoreResult{Backup: backup, Applied: applied, Apply: res, seen: leftBehind}, nil
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// backupProfile writes a tar.gz of everything restore may overwrite or delete (the syncable
// files, plus SQLite side files) under the state dir. Credentials and other excluded files are
// not included, because restore never touches them. The data of password managers is included
// (DESIGN section 61): the copy stays here, readable by this user only, and is never uploaded.
// want (nil = all) picks the files: an apply does not copy what it leaves alone (section 87).
func (e *Engine) backupProfile(m state.Mapping, want func(rel string) bool) (string, error) {
	if err := fsutil.MkdirPrivate(e.St.BackupDir()); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s-%s-%s.tar.gz", m.LogicalID, unsafeName.ReplaceAllString(filepath.Base(m.Path), "_"), time.Now().UTC().Format("20060102T150405Z"))
	final := freeBackupName(filepath.Join(e.St.BackupDir(), name))
	f, err := os.OpenFile(final+".part", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	gz := newPackWriter(f)
	ok := false
	defer func() {
		if !ok {
			_ = gz.Close() // after an error: stops its writer
			_ = f.Close()
			_ = os.Remove(final + ".part")
		}
	}()
	tw := tar.NewWriter(gz)
	add := func(rel, abs string, fi fs.FileInfo) error {
		hdr, err := tar.FileInfoHeader(fi, "")
		if err != nil {
			return err
		}
		hdr.Name = rel
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		in, err := os.Open(abs)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(tw, in)
		return err
	}
	walk := snapshot.WalkBackup
	if isChromium(m) {
		walk = snapshot.WalkChromium
	}
	err = walk(m.Path, e.Pol, func(rel, abs string, fi fs.FileInfo, r policy.Result) error {
		if want != nil && !want(rel) {
			return nil
		}
		if err := add(rel, abs, fi); err != nil {
			return err
		}
		if policy.IsSQLiteName(rel) || r.Handler == "chromehistory" {
			for _, side := range []string{"-wal", "-shm", "-journal"} {
				if sfi, err := os.Lstat(abs + side); err == nil && sfi.Mode().IsRegular() {
					if err := add(rel+side, abs+side, sfi); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if err := tw.Close(); err != nil {
		return "", err
	}
	if err := gz.Close(); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := fsutil.Rename(final+".part", final); err != nil {
		return "", err
	}
	ok = true
	return final, nil
}

// keptBackups is how many backups of a logical profile rotateBackups leaves.
const keptBackups = 20

// freeBackupName is path, or path with _02, _03, ... before .tar.gz when a backup was already made in this second: one
// apply must not replace the copy of another. "_" sorts after ".", so the names still sort by time.
func freeBackupName(path string) string {
	stem := strings.TrimSuffix(path, ".tar.gz")
	for i := 2; ; i++ {
		if _, err := os.Lstat(path); err != nil {
			return path
		}
		path = fmt.Sprintf("%s_%02d.tar.gz", stem, i)
	}
}

// rotateBackups keeps the newest n backups of this logical profile (only our own tarballs).
func (e *Engine) rotateBackups(pid string, n int) {
	ents, err := os.ReadDir(e.St.BackupDir())
	if err != nil {
		return
	}
	var mine []string
	for _, de := range ents {
		if strings.HasPrefix(de.Name(), pid+"-") && strings.HasSuffix(de.Name(), ".tar.gz") {
			mine = append(mine, de.Name())
		}
	}
	sort.Strings(mine)
	for i := 0; i < len(mine)-n; i++ {
		_ = os.Remove(filepath.Join(e.St.BackupDir(), mine[i]))
	}
}

// unchangedLayers finds the layers a restore does NOT apply but whose local state currently
// equals their base. Applying bookmarks rewrites places.sqlite, which lives in the native layer,
// so those layers' fingerprints must be refreshed afterwards or they would look user-modified.
func (e *Engine) unchangedLayers(ctx context.Context, m state.Mapping, applied map[string]string, st *snapshot.Staged) map[string]string {
	out := map[string]string{}
	if st == nil {
		return out
	}
	for _, l := range layersOf(m) {
		if _, ok := applied[l.Name]; ok {
			continue
		}
		base, _ := e.St.Base(m.Key(), l.Name)
		if base == "" {
			continue
		}
		if changed, err := e.localChanged(ctx, m, st, l, base); err == nil && !changed {
			out[l.Name] = base
		}
	}
	return out
}

// recordApplied fingerprints the local state right after a restore (see state.Applied). left is the profile as the
// restore left it: when it is another one by the time it was read for the fingerprint, somebody saved something in
// between, and no fingerprint is kept, or that would count as synced and never be sent (DESIGN section 75).
func (e *Engine) recordApplied(ctx context.Context, m state.Mapping, applied map[string]string, layers map[string]*snapshot.Manifest, pre map[string]string, idx *snapshot.FileIndex, left *seenProfile) {
	if err := e.St.MkdirData(e.St.TmpDir()); err != nil {
		return
	}
	st, err := e.stage(m, idx) // every reused entry is checked against the file's current signature
	if err != nil {
		e.warnf("could not fingerprint restored state: %v", err)
		return
	}
	defer st.Cleanup()
	type print struct{ layer, snapshot, sum string }
	var prints []print
	blind := false // a layer whose manifest could not be read: the index would lack its marks
	for _, l := range layersOf(m) {
		sid, ok := applied[l.Name]
		var stab *snapshot.Manifest
		if ok {
			stab = layers[l.Target]
		} else if sid, ok = pre[l.Name]; ok {
			var err error
			_, _, stab, err = e.LoadManifest(ctx, m.LogicalID, l.Name, sid)
			blind = blind || err != nil
		} else {
			continue
		}
		man, _, _, err := e.buildOnBase(ctx, st, l, stab)
		if err != nil {
			continue
		}
		if ok {
			e.noteRules(m, l.Name, st, man, stab)
		}
		e.carryHeld(m, l, man, stab)
		st.CarryDeferred(man, stab, l.Target) // what the apply left alone counts as the snapshot's, as in a push
		e.withLook(m, man, stab, l.Target)
		man.Stabilise(stab)
		raw, err := man.Marshal()
		if err != nil {
			continue
		}
		prints = append(prints, print{l.Name, sid, manifestSum(raw)})
	}
	// The files as they are now are the next push's index: it need not read what was just written. Its verdict "nothing
	// changed" stays with the push, which compares the layers themselves (Complete is false).
	index := st.Index(e.indexEnv(m))
	index.Complete = false
	now, err := snapshot.TakeSeen(m.Path, e.Pol, isChromium(m))
	untouched := err == nil && left != nil && left.files.Changed(now) == ""
	for _, p := range prints {
		if !untouched {
			p.snapshot, p.sum = "", ""
		}
		_ = e.St.SetApplied(m.Key(), p.layer, p.snapshot, p.sum)
	}
	if untouched && !blind && !isChromium(m) && len(prints) == len(layersOf(m)) {
		_ = snapshot.SaveIndex(e.St.IndexPath(m.Key()), index) // without one the next push reads everything
	}
}

// unchangedOnDisk answers, from the file index of the last push, whether the local file already holds exactly the
// content of a snapshot entry: the index entry is hashed and plain, its stat signature still matches the file, its
// chunks are the entry's chunks and the permissions are the ones a restore would set. nil without an index.
func unchangedOnDisk(profile string, idx *snapshot.FileIndex) func(string, snapshot.FileEntry) bool {
	if idx == nil {
		return nil
	}
	return func(rel string, fe snapshot.FileEntry) bool {
		ie, ok := idx.Files[rel]
		if !ok || !ie.Hashed || !ie.Plain || ie.Unsafe || len(ie.Chunks) != len(fe.Chunks) || ie.StagedSize != fe.Size {
			return false
		}
		for i := range ie.Chunks {
			if ie.Chunks[i] != fe.Chunks[i] {
				return false
			}
		}
		sig, ok := snapshot.SigOfPath(filepath.Join(profile, rel))
		return ok && sig == ie.Sig && sig.Size == fe.Size && snapshot.SameMode(sig, snapshot.ClampFileMode(fe.Mode))
	}
}

// writesPlaces says whether a restore writes places.sqlite as a file (it is part of the browser's own layer).
func writesPlaces(layers map[string]*snapshot.Manifest) bool {
	for _, man := range layers {
		if _, ok := man.Files["places.sqlite"]; ok {
			return true
		}
	}
	return false
}

// baseBookmarks are the bookmarks of the common layer this computer is on (its folded merge, else its base). A restore of
// only the browser's own layer replaces places.sqlite with the copy another computer uploaded, and that copy's bookmarks
// can be older than the common layer: a bookmark merged or resolved since would be undone on disk, and the next push
// would send the old bookmark back up (DESIGN section 59). Nil when there are none; when they cannot be read, the profile
// is marked as waiting for them.
func (e *Engine) baseBookmarks(ctx context.Context, m state.Mapping) *places.Tree {
	base, _ := e.St.Base(m.Key(), "common")
	if base == "" {
		return nil
	}
	man, _ := e.loadFolded(m, "common", base)
	if man == nil {
		var err error
		if _, _, man, err = e.LoadManifest(ctx, m.LogicalID, "common", base); err != nil {
			e.warnf("bookmarks of %s could not be read before the restore: %v", m.Path, err)
			e.setBookmarksPending(m, true)
			return nil
		}
	}
	if man == nil {
		return nil
	}
	return man.Bookmarks
}
