package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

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
		if base, _ := e.St.Base(m.Key(), l.Name); base != "" {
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
}

// FirstTransfer does the one-time first exchange of a linked profile with a synced profile that already has data:
// "adopt" makes the local files the synced copy, "merge" keeps both sides (a union; differing values are recorded
// as conflicts). It backs the profile up first, refuses while the browser has the profile open (ErrInUse) and
// clears the pending intent when it has finished, so it runs once: afterwards every layer has a base.
func (e *Engine) FirstTransfer(ctx context.Context, m state.Mapping, intent string) (*TransferResult, error) {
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
			if res.Backup, err = e.backupProfile(m); err != nil {
				return nil, fmt.Errorf("backup failed, nothing was changed: %w", err)
			}
			me := *e
			me.Merger = &ThreeWay{AllowNoBase: true, Attempts: 8, Sleep: time.Sleep}
			res.Pushed, err = me.PushProfile(ctx, m)
			if err != nil {
				return res, err
			}
			// a layer that is empty locally is not pushed (so it has no base): take the synced one
			if rest, err := e.layersLackingBase(ctx, m, 0); err == nil && len(rest) > 0 {
				rr, err := e.RestoreProfile(ctx, m, RestoreOpts{Layers: rest})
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
// places.sqlite exists and the browser is closed. The common layer is restored on top of its own head (which has just
// been synced, so nothing local is lost): RestoreProfile backs the profile up first, applies the bookmarks and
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
	if base, _ := e.St.Base(m.Key(), "common"); base != head {
		return errors.New("the synced profile changed meanwhile; the bookmarks are added in the next round")
	}
	if _, err := e.RestoreProfile(ctx, m, RestoreOpts{Layers: []string{"common"}}); err != nil {
		return err
	}
	if e.freshMapping(m).BookmarksPending {
		return errors.New("the synced bookmarks could not be written into places.sqlite yet")
	}
	return nil
}
