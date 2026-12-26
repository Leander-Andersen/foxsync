package engine

import (
	"context"
	"errors"
	"slices"
	"time"

	"foxsync/internal/diag"
	"foxsync/internal/merge"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
)

// The engine's side of the diagnostics module (DESIGN section 101): each step of a sync says how it ended. Only values
// of closed lists and numbers leave this file; names, paths and error texts stay here.

// slowStep is how long a step may take before it counts as slow.
func slowStep() time.Duration { return testknob.Millis("FOXSYNC_TEST_DIAG_SLOW_MS", time.Minute) }

// diagCode classifies what the engine itself returns; the rest is diag.Classify's.
func diagCode(err error) diag.Code {
	var inUse *ErrInUse
	var changed *ErrChanged
	var conflict *ConflictError
	switch {
	case errors.As(err, &inUse):
		return diag.CodeBrowserRunning
	case errors.As(err, &changed):
		return diag.CodeChangedMeanwhile
	case errors.As(err, &conflict):
		return diag.CodeConflict
	}
	if _, ok := IsNeedKey(err); ok {
		return diag.CodeKeyMissing
	}
	return diag.Classify(err)
}

// diagDone records how a step of one profile ended, when it is worth telling: it failed, it was slow, or files had to
// be left out.
func (e *Engine) diagDone(step diag.Step, m state.Mapping, start time.Time, err error, res []LayerResult) {
	// stopped by the person, or another foxsync program has the profile: nothing went wrong
	if e.readOnly || errors.Is(err, context.Canceled) || errors.Is(err, state.ErrLocked) {
		return
	}
	o := diag.Obs{Step: step, Browser: diag.ParseBrowser(m.Family), Duration: time.Since(start)}
	unreadable := 0
	for _, r := range res {
		o.Files += r.Files
		o.Bytes += r.Bytes
		for _, s := range r.Skipped {
			if !slices.Contains(r.SkippedBefore, s) {
				unreadable++
			}
		}
	}
	rec := diag.For(e.St)
	if unreadable > 0 {
		u := o
		u.Code, u.Count = diag.CodeFileUnreadable, unreadable
		rec.Record(u)
	}
	switch {
	case err != nil:
		o.Code = diagCode(err)
	case slices.ContainsFunc(res, func(r LayerResult) bool { return r.Status == StConflict }):
		o.Code = diag.CodeConflict
	case o.Duration >= slowStep():
		o.Code = diag.CodeSlow
	default:
		return
	}
	rec.Record(o)
}

// diagConflicts records how many new conflicts of each kind a merge left for the person, and nothing else of them.
func (e *Engine) diagConflicts(entries []snapshot.ConflictEntry) {
	n := map[diag.Kind]int{}
	for _, c := range entries {
		if !c.Auto {
			n[diag.ParseKind(merge.RuleKindOf(c.Kind, c.Key))]++
		}
	}
	for kind, count := range n {
		diag.For(e.St).Record(diag.Obs{Step: diag.StepMerge, Code: diag.CodeConflict, Kind: kind, Count: count})
	}
}
