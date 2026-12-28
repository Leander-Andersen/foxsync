package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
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

// diagHold collects what the steps inside a first transfer report, so that one failure is one event: a first transfer
// that fails is reported as that and not as its push or apply too.
type diagHold struct{ seen []diag.Obs }

type diagHoldKey struct{}

// diagFirstTransfer runs a first transfer and reports it.
func (e *Engine) diagFirstTransfer(ctx context.Context, m state.Mapping, run func(context.Context) (*TransferResult, error)) (*TransferResult, error) {
	start := time.Now()
	hold := &diagHold{}
	res, err := run(context.WithValue(ctx, diagHoldKey{}, hold))
	rec := diag.For(e.St)
	for _, o := range hold.seen {
		// a failure the transfer got over (merged but not applied, say) counts; one that ended it is reported below
		if err == nil || o.Code == diag.CodeFileUnreadable {
			rec.Record(o)
		}
	}
	// a first transfer takes as long as the profile is large: never "slow"
	e.diagDone(ctx, diag.StepFirstTransfer, m, start, err, nil, true)
	return res, err
}

// diagDone records how a step of one profile ended, when it is worth telling: it failed, it was slow (unless mayTake),
// or files had to be left out.
func (e *Engine) diagDone(ctx context.Context, step diag.Step, m state.Mapping, start time.Time, err error, res []LayerResult, mayTake bool) {
	// stopped by the person, another foxsync program has the profile, or the browser is open and it waits for that:
	// nothing went wrong
	var inUse *ErrInUse
	if e.readOnly || errors.Is(err, context.Canceled) || errors.Is(err, state.ErrLocked) || errors.As(err, &inUse) {
		return
	}
	diagSummary(ctx, step, start, err)
	o := diag.Obs{Step: step, Browser: diag.ParseBrowser(m.Family), Duration: time.Since(start)}
	unreadable, unsent := 0, 0
	for _, r := range res {
		o.Files += r.Files
		o.Bytes += r.Bytes
		for _, s := range r.Skipped {
			switch {
			case slices.Contains(r.SkippedBefore, s):
			case strings.HasPrefix(s, notSentPrefix):
				unsent++
			case !isContainerNotice(s):
				unreadable++
			}
		}
	}
	record := diag.For(e.St).Record
	if hold, inside := ctx.Value(diagHoldKey{}).(*diagHold); inside {
		record = func(o diag.Obs) { hold.seen = append(hold.seen, o) }
		mayTake = true
	}
	if unreadable > 0 {
		u := o
		u.Code, u.Count = diag.CodeFileUnreadable, unreadable
		record(u)
	}
	if unsent > 0 { // a first upload that left something out says so
		u := o
		u.Code, u.Count = diag.CodeBrowserRunning, unsent
		record(u)
	}
	switch {
	case err != nil:
		o.Code = diagCode(err)
	case slices.ContainsFunc(res, func(r LayerResult) bool { return r.Status == StConflict }):
		o.Code = diag.CodeConflict
	case !mayTake && o.Duration >= slowStep():
		o.Code = diag.CodeSlow
	default:
		return
	}
	record(o)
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
