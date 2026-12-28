package engine

import (
	"context"
	"fmt"
	"time"

	"foxsync/internal/diag"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

type PullResult struct {
	Layer string
	Head  string // "" when the layer has no snapshots yet
	New   bool   // head differs from our base
	Blobs int    // blobs downloaded
}

// PullProfile downloads the remote head snapshot of each layer into the local (encrypted)
// cache and records it as "pulled". Nothing in the profile directory is touched.
func (e *Engine) PullProfile(ctx context.Context, m state.Mapping) ([]PullResult, error) {
	start := time.Now()
	ctx = e.diagBegin(ctx, m)
	res, err := e.pullProfile(ctx, m)
	e.diagDone(ctx, diag.StepPull, m, start, err, nil, false)
	return res, err
}

func (e *Engine) pullProfile(ctx context.Context, m state.Mapping) ([]PullResult, error) {
	ctx, unlock, lerr := e.lockProfile(ctx, m)
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	e, kerr := e.scoped(ctx, m.LogicalID)
	if kerr != nil {
		return nil, kerr
	}
	var out []PullResult
	heads := e.headsAhead(ctx, m)
	for _, l := range layersOf(m) {
		head, err := heads(l.Name)
		if err != nil {
			return out, err
		}
		r := PullResult{Layer: l.Name, Head: head}
		if head != "" {
			began := time.Now()
			head, pm, n, err := e.fetchHead(ctx, m.LogicalID, l.Name, head)
			if run := diag.RunOf(ctx); run != nil && (err != nil || n > 0) {
				s := diag.Stage{Step: diag.DetailDownload, Layer: diag.ParseLayer(l.Target), DurationMS: diag.Millis(time.Since(began))}
				if err != nil {
					s.Result, s.Code = diag.ResultFailed, diagCode(err)
				} else {
					s.Found = diagCounts(pm, 0)
				}
				run.Step(s)
			}
			if err != nil {
				return out, fmt.Errorf("layer %s: %w", l.Name, err)
			}
			if err := checkManifestFamily(m, pm, l.Name); err != nil {
				return out, err
			}
			r.Head, r.Blobs = head, n
			if err := e.St.SetPulled(m.Key(), l.Name, head); err != nil {
				return out, err
			}
			base, _ := e.St.Base(m.Key(), l.Name)
			r.New = base != head
		}
		out = append(out, r)
	}
	e.pruneCache(30 * 24 * time.Hour)
	return out, nil
}

// Status of one linked profile.
type LayerStatus struct {
	Layer   string
	Base    string
	Head    string
	Pulled  string
	Waits   bool  // something is still to be written into this profile (Engine.Waits)
	Changed *bool // local changes since base (only with --changes)
	// Changes: the names of what differs here (only with --changes). Waiting: what a background sync holds back.
	Changes []string
	Waiting string
	// Deferred: files a running browser holds locked right now (only with --changes); they keep
	// their base entry and are sent when the browser closes.
	Deferred []string
	// Skipped: files that cannot be read or backed up (only with --changes); left out, the base entry is kept.
	Skipped []string
}

type ProfileStatus struct {
	Mapping state.Mapping
	Exists  bool
	InUse   bool
	Why     string
	Layers  []LayerStatus
	Deleted bool  // the logical profile no longer exists on the server (stale mapping)
	NeedKey error // set when this device lacks the profile's key: nothing else is filled in
}

func (e *Engine) StatusProfile(ctx context.Context, m state.Mapping, checkChanges bool) (*ProfileStatus, error) {
	return e.statusProfile(ctx, m, checkChanges)
}

// comparing is e for looking at what a push would send: containers are matched first, in memory only.
func (e *Engine) comparing(ctx context.Context, m state.Mapping) (*Engine, error) {
	c := *e
	c.memRec = new([]byte)
	return &c, c.identifyContainers(ctx, m)
}

func (e *Engine) statusProfile(ctx context.Context, m state.Mapping, checkChanges bool) (*ProfileStatus, error) {
	ps := &ProfileStatus{Mapping: m}
	if err := e.CheckKey(ctx, m.LogicalID); err != nil {
		if _, ok := IsDeleted(err); ok {
			ps.Exists = dirExists(m.Path)
			ps.Deleted = true
			return ps, nil
		}
		if _, ok := IsNeedKey(err); ok {
			ps.Exists = dirExists(m.Path)
			ps.NeedKey = err
			return ps, nil
		}
		return nil, err
	}
	e, _ = e.scoped(ctx, m.LogicalID)
	ps.Exists = dirExists(m.Path)
	if ps.Exists {
		ps.InUse, ps.Why = inUse(m.Path)
	}
	var st *snapshot.Staged
	if checkChanges && ps.Exists {
		if err := e.St.MkdirData(e.St.TmpDir()); err != nil {
			return nil, err
		}
		ctx, unlock, err := e.lockProfile(ctx, m)
		if err != nil {
			return nil, err
		}
		defer unlock()
		if e, err = e.comparing(ctx, m); err != nil {
			return nil, err
		}
		if st, err = e.stage(m, nil); err != nil {
			return nil, err
		}
		defer st.Cleanup()
	}
	for _, l := range layersOf(m) {
		ls := LayerStatus{Layer: l.Name}
		var err error
		if ls.Head, err = e.API.Head(ctx, m.LogicalID, l.Name); err != nil {
			return nil, err
		}
		ls.Base, _ = e.St.Base(m.Key(), l.Name)
		ls.Waits = e.Waits(ctx, m, l.Name, ls.Base, ls.Head)
		ls.Skipped = e.St.Skipped(m.Key(), l.Name) // as recorded by the last push; --changes below re-checks live
		ls.Pulled, _ = e.St.Pulled(m.Key(), l.Name)
		if st != nil {
			man, bm, changed, err := e.localDiff(ctx, m, st, l, ls.Base)
			if err == nil && changed && bm != nil {
				ls.Changes, _ = changes(bm, man)
			}
			if err != nil {
				return nil, err
			}
			ls.Changed = &changed
			ls.Deferred = st.DeferredFor(l.Target)
			ls.Skipped = st.SkippedFor(l.Target)
		}
		ls.Waiting = e.WaitingNote(m, l.Name)
		ps.Layers = append(ps.Layers, ls)
	}
	return ps, nil
}

func (e *Engine) localChanged(ctx context.Context, m state.Mapping, st *snapshot.Staged, l layerSpec, base string) (bool, error) {
	_, _, changed, err := e.localDiff(ctx, m, st, l, base)
	return changed, err
}

// localDiff is localChanged with the two manifests it compared (bm is nil when there is nothing to compare with).
func (e *Engine) localDiff(ctx context.Context, m state.Mapping, st *snapshot.Staged, l layerSpec, base string) (man, bm *snapshot.Manifest, changed bool, err error) {
	build := func(bm *snapshot.Manifest) error {
		man, _, _, err = e.buildOnBase(ctx, st, l, bm)
		return err
	}
	if base == "" {
		if err := build(nil); err != nil {
			return nil, nil, false, err
		}
		e.carryBase(m, st, l, man, nil)
		return man, nil, len(man.Files) > 0 || len(man.Prefs) > 0 || man.Bookmarks != nil, nil
	}
	bm, raw := e.loadFolded(m, l.Name, base)
	folded := bm != nil
	if !folded {
		var err error
		if _, raw, bm, err = e.LoadManifest(ctx, m.LogicalID, l.Name, base); err != nil {
			if IsLostBase(err) {
				err = build(nil)
				return man, nil, true, err // nothing to compare with: treat the local data as changed, the next push merges it
			}
			return nil, nil, false, err
		}
	}
	if err := build(bm); err != nil {
		return nil, nil, false, err
	}
	e.carryBase(m, st, l, man, bm)
	e.withLook(m, man, bm, l.Target)
	man.Stabilise(bm)
	now, err := man.Marshal()
	if err != nil {
		return nil, nil, false, err
	}
	return man, bm, !e.sameAsBase(m, l.Name, base, now, raw, folded), nil
}
