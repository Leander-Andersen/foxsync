package engine

import (
	"context"
	"io"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/policy"
	"foxsync/internal/state"
)

// NewReadOnly is an engine that can only compare (foxsync doctor). Unlike Open it refreshes, migrates and writes
// nothing; snapshots are staged under tmp, which the caller owns and removes.
func NewReadOnly(st *state.State, cfg *state.Config, client *api.Client, pol *policy.Policy, tmp string) *Engine {
	c := *cfg
	return &Engine{St: st, Cfg: &c, API: client, Pol: pol, ks: newKeyState(), Out: io.Discard, Err: io.Discard, readOnly: true, tmp: tmp}
}

// LocalState is one layer of a profile folder compared with what this computer last synced.
type LocalState struct {
	Changed           bool
	Deferred, Skipped []string // not compared: held by the browser; cannot be read
	Err               error
}

// CompareProfile is StatusProfile's comparison of the profile folder (--changes) without anything else it does: the
// same staging and the same localDiff, per layer. keys are the profile's. warnings are those of the staging.
func (e *Engine) CompareProfile(ctx context.Context, m state.Mapping, keys *crypt.Keys) (layers map[string]LocalState, warnings []string, err error) {
	c := *e
	c.Keys, c.stageCtx = keys, ctx
	st, err := c.stage(m, nil)
	if err != nil {
		return nil, nil, err
	}
	defer st.Cleanup()
	out := map[string]LocalState{}
	for _, l := range layersOf(m) {
		base, err := c.St.Base(m.Key(), l.Name)
		ls := LocalState{Deferred: st.DeferredFor(l.Target), Skipped: st.SkippedFor(l.Target), Err: err}
		if err == nil {
			_, _, ls.Changed, ls.Err = c.localDiff(ctx, m, st, l, base)
		}
		out[l.Name] = ls
	}
	return out, st.Warnings, ctx.Err()
}
