package engine

import (
	"context"
	"fmt"
	"time"

	"foxsync/internal/state"
)

type heldKey struct{ key string }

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
