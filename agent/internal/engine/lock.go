package engine

import (
	"context"
	"fmt"
	"time"

	"foxsync/internal/state"
)

type heldKey struct{ key string }

// lockPath takes the per-profile lock of the local profile at path: the mapping's own lock when the
// profile is linked (the one push, pull and restore use), else a path-keyed one. The mapping is read
// fresh from disk, so a link made by another process is seen.
func (e *Engine) lockPath(ctx context.Context, path string) (context.Context, func(), error) {
	m := state.Mapping{Path: path}
	if cfg, err := e.St.LoadConfig(); err == nil {
		if lm := cfg.Mapping(path); lm != nil {
			m = *lm
		}
	}
	return e.lockProfile(ctx, m)
}

// updateCfg changes config.json under the config lock, from a fresh read, and refreshes e.Cfg.
func (e *Engine) updateCfg(fn func(*state.Config) error) error {
	c, err := e.St.UpdateConfig(fn)
	if err == nil && c != nil && e.Cfg != nil {
		*e.Cfg = *c
	}
	return err
}

// dropMappingsWhere removes every mapping for which match is true.
// The removed mappings are returned so the per-mapping device state can be forgotten too (forgetMappingState).
func dropMappingsWhere(c *state.Config, match func(state.Mapping) bool) []state.Mapping {
	kept := c.Mappings[:0:0]
	var dropped []state.Mapping
	for _, m := range c.Mappings {
		if !match(m) {
			kept = append(kept, m)
		} else {
			dropped = append(dropped, m)
		}
	}
	c.Mappings = kept
	return dropped
}

// forgetMappingState removes what the device keeps per mapping once the mapping is gone: the folded records (DESIGN
// section 55) and the change times.
func (e *Engine) forgetMappingState(ms []state.Mapping) {
	for _, m := range ms {
		e.St.DropChangeTimes(m.Key())
		e.St.DropFoldedAll(m.Key())
		e.St.DropSelfChangeAll(m.Key())
	}
}

// ProfileLockWait is how long a push/pull/restore waits for another foxsync process (typically the
// background daemon) that is working on the same profile.
var ProfileLockWait = 90 * time.Second

// lockProfile serialises every process on this device that pushes, pulls or applies one profile.
// It is re-entrant through the returned context (SyncProfile calls Push/Pull/Restore). The state
// (bases, pulled, ...) is always read from disk, so whatever the previous holder wrote is seen once
// the lock is taken.
func (e *Engine) lockProfile(ctx context.Context, m state.Mapping) (context.Context, func(), error) {
	k := m.Key()
	if h, ok := ctx.Value(heldKey{k}).(bool); ok && h {
		return ctx, func() {}, nil
	}
	unlock, err := e.St.LockProfile(k, ProfileLockWait, func() {
		if e.Err != nil {
			fmt.Fprintln(e.Err, "background sync is working on this profile, waiting...")
		}
	})
	if err != nil {
		return ctx, nil, fmt.Errorf("another foxsync process is still working on this profile (waited %s): %w", ProfileLockWait, err)
	}
	return context.WithValue(ctx, heldKey{k}, true), unlock, nil
}
