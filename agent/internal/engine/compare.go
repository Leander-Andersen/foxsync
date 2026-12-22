package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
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
	// Oldest is the earliest modification time among the files that differ: that difference has waited at least this
	// long (zero: not known).
	Oldest time.Time
	Err    error
}

// CompareProfile is StatusProfile's comparison of the profile folder (--changes) without anything else it does: the
// same staging and the same localDiff, per layer. keys are the profile's.
func (e *Engine) CompareProfile(ctx context.Context, m state.Mapping, keys *crypt.Keys) (map[string]LocalState, error) {
	c := *e
	c.Keys, c.stageCtx = keys, ctx
	st, err := c.stage(m, nil)
	if err != nil {
		return nil, err
	}
	defer st.Cleanup()
	out := map[string]LocalState{}
	for _, l := range layersOf(m) {
		base, err := c.St.Base(m.Key(), l.Name)
		ls := LocalState{Deferred: st.DeferredFor(l.Target), Skipped: st.SkippedFor(l.Target), Err: err}
		if err == nil {
			var man, bm *snapshot.Manifest
			man, bm, ls.Changed, ls.Err = c.localDiff(ctx, m, st, l, base)
			if ls.Changed && bm != nil {
				ls.Oldest = oldestDifference(m, man, bm)
			}
		}
		out[l.Name] = ls
	}
	return out, ctx.Err()
}

// oldestDifference dates what differs by the files it came from. Something removed has no file left and is not dated.
func oldestDifference(m state.Mapping, man, bm *snapshot.Manifest) (oldest time.Time) {
	note := func(t time.Time) {
		if oldest.IsZero() || t.Before(oldest) {
			oldest = t
		}
	}
	entry := func(a snapshot.FileEntry, b snapshot.FileEntry, had bool) {
		if !had || !slices.Equal(a.Chunks, b.Chunks) {
			note(time.Unix(a.MTime, 0))
		}
	}
	file := func(name string) {
		if fi, err := os.Stat(filepath.Join(m.Path, name)); err == nil {
			note(fi.ModTime())
		}
	}
	for rel, a := range man.Files {
		b, had := bm.Files[rel]
		entry(a, b, had)
	}
	for id, x := range man.Extensions {
		y := bm.Extensions[id]
		if y == nil {
			y = &snapshot.ExtRecord{}
		}
		if x.XPI != nil {
			var b snapshot.FileEntry
			if y.XPI != nil {
				b = *y.XPI
			}
			entry(*x.XPI, b, y.XPI != nil)
		}
		for k, a := range x.Storage {
			b, had := y.Storage[k]
			entry(a, b, had)
		}
	}
	prefs, marks := "prefs.js", "places.sqlite"
	if isChromium(m) {
		prefs, marks = "Preferences", "Bookmarks"
	}
	if len(man.Prefs)+len(bm.Prefs) > 0 && !reflect.DeepEqual(man.Prefs, bm.Prefs) {
		file(prefs)
	}
	if man.Bookmarks != nil && !reflect.DeepEqual(man.Bookmarks, bm.Bookmarks) {
		file(marks)
	}
	return oldest
}
