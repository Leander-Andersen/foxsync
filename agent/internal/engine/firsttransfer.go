package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"foxsync/internal/merge"
	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// freshMapping returns the mapping of m's path as config.json holds it now (another process may have changed
// the first-transfer intent or the bookmarks flag), else m itself.
func (e *Engine) freshMapping(m state.Mapping) state.Mapping {
	if cfg, err := e.St.LoadConfig(); err == nil {
		if lm := cfg.Mapping(m.Path); lm != nil {
			return *lm
		}
	}
	return m
}

// changeMapping edits the saved mapping of path (nothing happens when it is not linked).
func (e *Engine) changeMapping(path string, fn func(*state.Mapping)) {
	err := e.updateCfg(func(c *state.Config) error {
		if m := c.Mapping(path); m != nil {
			fn(m)
		}
		return nil
	})
	if err != nil {
		e.warnf("could not update the link of %s: %v", path, err)
	}
}

// setBookmarksPending records whether the synced bookmarks are still missing from a linked profile.
func (e *Engine) setBookmarksPending(m state.Mapping, v bool) {
	if cur := e.freshMapping(m); cur.Path != m.Path || cur.BookmarksPending == v {
		return
	}
	e.changeMapping(m.Path, func(x *state.Mapping) { x.BookmarksPending = v })
}

// NeedsFirstTransfer says whether a linked profile never exchanged data with a synced profile that already has some:
// a layer without a base while the server has a head for it. Heads come from the cache (maxAge).
func (e *Engine) NeedsFirstTransfer(ctx context.Context, m state.Mapping, maxAge time.Duration) (bool, error) {
	ls, err := e.layersLackingBase(ctx, m, maxAge)
	return len(ls) > 0, err
}

func (e *Engine) layersLackingBase(ctx context.Context, m state.Mapping, maxAge time.Duration) ([]string, error) {
	var out []string
	for _, l := range layersOf(m) {
		base, err := e.St.Base(m.Key(), l.Name)
		if err != nil {
			return nil, err // not "never synced": that would let a first transfer replace the local files
		}
		if base != "" {
			continue
		}
		head, err := e.HeadCached(ctx, m.LogicalID, l.Name, maxAge)
		if err != nil {
			return nil, err
		}
		if head != "" {
			out = append(out, l.Name)
		}
	}
	return out, nil
}

// OnlyOwnPartMissing: a Chromium profile that has synced its shared part and only never the browser's own one.
func (e *Engine) OnlyOwnPartMissing(m state.Mapping) bool {
	if !isChromium(m) {
		return false
	}
	base, err := e.St.Base(m.Key(), policy.Common)
	return err == nil && base != ""
}

// SetFirstTransfer records the intent on a linked profile (a stuck link from before the intent existed gets "merge").
func (e *Engine) SetFirstTransfer(m state.Mapping, intent string) {
	e.changeMapping(m.Path, func(x *state.Mapping) { x.FirstTransfer = intent })
}

// TransferResult is what a first transfer did.
type TransferResult struct {
	Intent  string
	Backup  string // tarball of the local files taken before anything changed
	Restore *RestoreResult
	Pushed  []LayerResult // merge: what was committed or merged
	SignIn  []string      // add-ons that start without data here (DESIGN section 61)
}

// FirstTransfer does the one-time first exchange of a linked profile with a synced profile that already has data:
// "adopt" makes the local files the synced copy, "merge" keeps both sides (a union; differing values are recorded
// as conflicts). It backs the profile up first, refuses while the browser has the profile open (ErrInUse) and
// clears the pending intent when it has finished, so it runs once: afterwards every layer has a base.
func (e *Engine) FirstTransfer(ctx context.Context, m state.Mapping, intent string) (*TransferResult, error) {
	ctx = e.diagBegin(ctx, m)
	res, err := e.diagFirstTransfer(ctx, m, func(ctx context.Context) (*TransferResult, error) { return e.firstTransfer(ctx, m, intent) })
	return res, err
}

func (e *Engine) firstTransfer(ctx context.Context, m state.Mapping, intent string) (*TransferResult, error) {
	m = e.freshMapping(m)
	if intent == "" {
		intent = m.FirstTransfer
	}
	if intent == "" {
		intent = state.TransferMerge
	}
	if intent != state.TransferAdopt && intent != state.TransferMerge {
		return nil, fmt.Errorf("unknown first-transfer intent %q", intent)
	}
	ctx, unlock, lerr := e.lockProfile(ctx, m)
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	if !dirExists(m.Path) {
		return nil, fmt.Errorf("profile directory %s does not exist", m.Path)
	}
	if in, why := inUse(m.Path); in {
		return nil, &ErrInUse{Why: why}
	}
	need, err := e.layersLackingBase(ctx, m, 0)
	if err != nil {
		return nil, err
	}
	res := &TransferResult{Intent: intent}
	if len(need) > 0 {
		switch intent {
		case state.TransferAdopt:
			rr, err := e.RestoreProfile(ctx, m, RestoreOpts{Layers: need}) // backs up first
			if err != nil {
				return nil, err
			}
			res.Restore, res.Backup = rr, rr.Backup
		default:
			if res.Backup, err = e.backupProfile(m, nil); err != nil {
				return nil, fmt.Errorf("backup failed, nothing was changed: %w", err)
			}
			e.rotateBackups(m.LogicalID, keptBackups)
			me := *e
			me.Merger = &ThreeWay{AllowNoBase: true, Attempts: 8, Sleep: time.Sleep}
			res.Pushed, err = me.PushProfile(ctx, m)
			if err != nil {
				return res, err
			}
			// a layer that is empty locally is not pushed (so it has no base): take the synced one
			if rest, err := e.layersLackingBase(ctx, m, 0); err == nil && len(rest) > 0 {
				rr, err := e.RestoreProfile(ctx, m, RestoreOpts{Layers: rest, seen: e.seenAfter(res.Pushed)})
				if err != nil {
					return res, err
				}
				res.Restore = rr
			}
		}
		if left, err := e.layersLackingBase(ctx, m, 0); err != nil {
			return res, err
		} else if len(left) > 0 {
			return res, fmt.Errorf("the first transfer did not finish (layers without a base: %v)", left)
		}
		res.SignIn = snapshot.SignInNotices(m.Path)
	}
	e.changeMapping(m.Path, func(x *state.Mapping) { x.FirstTransfer = "" })
	return res, nil
}

// ResolveBookmarksPending finishes a profile whose synced bookmarks were not applied yet: once the browser is closed
// and its places.sqlite exists, it syncs the profile (bookmarks stay out of that push), then re-applies the common
// layer, which backs the profile up first and writes the bookmarks. It returns true when nothing is pending any more.
func (e *Engine) ResolveBookmarksPending(ctx context.Context, m state.Mapping) (bool, error) {
	m = e.freshMapping(m)
	if !m.BookmarksPending {
		return true, nil
	}
	if _, err := os.Stat(filepath.Join(m.Path, "places.sqlite")); err != nil {
		return false, nil // the browser has not created it yet
	}
	ctx, unlock, lerr := e.lockProfile(ctx, m)
	if lerr != nil {
		return false, lerr
	}
	defer unlock()
	if in, why := inUse(m.Path); in {
		return false, &ErrInUse{Why: why}
	}
	o := e.syncProfile(ctx, m)
	e.noteSync(o)
	if o.Err != nil {
		return false, o.Err
	}
	if o.Conflict != nil {
		return false, o.Conflict
	}
	if err := e.applyPendingBookmarks(ctx, m); err != nil {
		return false, err
	}
	return !e.freshMapping(m).BookmarksPending, nil
}

// applyPendingBookmarks writes the common layer's bookmarks into a profile flagged BookmarksPending, when its
// places.sqlite exists and the browser is closed. The common layer is restored on top of its own head (the profile is
// pushed right before, so nothing local is lost): RestoreProfile backs the profile up first, applies the bookmarks and
// clears the flag. Nil when nothing is pending or it is not possible yet; an error when it did not work.
func (e *Engine) applyPendingBookmarks(ctx context.Context, m state.Mapping) error {
	m = e.freshMapping(m)
	if !m.BookmarksPending {
		return nil
	}
	if _, err := os.Stat(filepath.Join(m.Path, "places.sqlite")); err != nil {
		return nil
	}
	if in, _ := inUse(m.Path); in {
		return nil
	}
	ctx, unlock, lerr := e.lockProfile(ctx, m)
	if lerr != nil {
		return lerr
	}
	defer unlock()
	head, err := e.API.Head(ctx, m.LogicalID, "common")
	if err != nil {
		return err
	}
	if head == "" {
		e.setBookmarksPending(m, false)
		return nil
	}
	moved := errors.New("the synced profile changed meanwhile; the bookmarks are added in the next round")
	if base, _ := e.St.Base(m.Key(), "common"); base != head {
		return moved
	}
	dbPath := filepath.Join(m.Path, "places.sqlite")
	if ver, err := places.UserVersion(dbPath); err != nil || !places.KnownSchemas[ver] {
		// not a database foxsync can write to: say so without a backup and restore on every retry
		return fmt.Errorf("places.sqlite has a schema foxsync does not know yet; the synced bookmarks wait (user_version %d)", ver)
	}
	// The caller's sync read the profile a while ago, and the browser may have run since: push again, so that what it
	// saved is sent first and the restore below gets a picture to compare with (DESIGN section 75).
	sent, err := e.PushProfile(ctx, m)
	if err != nil {
		return err
	}
	if head, err = e.API.Head(ctx, m.LogicalID, "common"); err != nil {
		return err
	}
	if base, _ := e.St.Base(m.Key(), "common"); base != head {
		return moved
	}
	merged, err := e.mergedPendingBookmarks(ctx, m, head)
	if err != nil {
		return fmt.Errorf("the bookmarks added in this profile meanwhile could not be read, so the synced ones wait: %w", err)
	}
	if _, err := e.RestoreProfile(ctx, m, RestoreOpts{Layers: []string{"common"}, seen: e.seenAfter(sent)}); err != nil {
		return err // backed up first; the head's bookmarks replace the browser's own set
	}
	if e.freshMapping(m).BookmarksPending {
		return errors.New("the synced bookmarks could not be written into places.sqlite yet")
	}
	if merged != nil {
		// keep what the user added in the new profile meanwhile: the next push sends it as an ordinary local change
		if _, err := places.Apply(dbPath, merged); err != nil {
			e.warnf("could not keep the bookmarks added in %s meanwhile: %v (they are in the backup)", m.Path, err)
		}
	}
	return nil
}

// mergedPendingBookmarks is the union of the synced bookmarks (head of the common layer) and the bookmarks the profile's
// own places.sqlite holds now, by the same three-way merge a push uses with an empty base. Nil when the profile has
// nothing the synced set lacks: then the head's bookmarks simply apply. When either side cannot be read it is an error,
// never "nothing was added".
func (e *Engine) mergedPendingBookmarks(ctx context.Context, m state.Mapping, head string) (*places.Tree, error) {
	se, err := e.scoped(ctx, m.LogicalID)
	if err != nil {
		return nil, err
	}
	_, _, man, err := se.LoadHeadManifest(ctx, m.LogicalID, "common", head)
	if err != nil || man.Bookmarks == nil {
		return nil, err
	}
	return e.unionBookmarks(m, man.Bookmarks)
}

// withOwnBookmarks is t, and while the synced bookmarks still wait to be written into the profile also what its own
// places.sqlite holds: that was never sent, and the file is about to be replaced.
func (e *Engine) withOwnBookmarks(m state.Mapping, t *places.Tree) (*places.Tree, error) {
	if t == nil || !e.freshMapping(m).BookmarksPending {
		return t, nil
	}
	if _, err := os.Stat(filepath.Join(m.Path, "places.sqlite")); err != nil {
		return t, nil
	}
	u, err := e.unionBookmarks(m, t)
	if u == nil {
		u = t
	}
	return u, err
}

// unionBookmarks: nil when the profile's places.sqlite has nothing that synced lacks.
func (e *Engine) unionBookmarks(m state.Mapping, synced *places.Tree) (*places.Tree, error) {
	local, err := places.Extract(filepath.Join(m.Path, "places.sqlite"))
	if err != nil || local == nil {
		return nil, err
	}
	res, err := merge.Merge(nil, &snapshot.Manifest{Layer: "common", Bookmarks: local}, &snapshot.Manifest{Layer: "common", Bookmarks: synced}, merge.Options{Now: time.Now().Unix(), TmpDir: e.St.TmpDir()})
	if err != nil || res.Manifest.Bookmarks == nil {
		return nil, err
	}
	b, _ := local.Counts()
	hb, _ := synced.Counts()
	if len(res.Manifest.Bookmarks.Nodes) <= len(synced.Nodes) && b <= hb {
		return nil, nil
	}
	return res.Manifest.Bookmarks, nil
}
