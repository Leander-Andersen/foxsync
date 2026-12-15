package daemon

import (
	"context"
	"strings"
	"time"

	"foxsync/internal/api"
)

const (
	basesRefresh     = time.Hour       // report again even when nothing changed
	basesRetry       = 5 * time.Minute // after a failed report
	basesUnsupported = 24 * time.Hour  // an older server without PUT /api/bases is asked again this rarely, silently
)

// basesReporter tells the server which snapshots this computer holds as bases, so its retention never prunes them.
// It is cheap: it sends only when the set changed since the last successful report, or every hour.
type basesReporter struct {
	key      string // fingerprint of the last successfully reported set
	sentAt   time.Time
	failedAt time.Time
	unsupAt  time.Time // when an old server last answered 404/405
}

func basesKey(b []api.BaseReport) string {
	var sb strings.Builder
	for _, r := range b {
		sb.WriteString(r.ProfileID + "/" + r.Layer + "/" + r.SnapshotID + "\n")
	}
	return sb.String()
}

// maybe reports when due and returns the error of a failed report (nil when nothing was due, it worked, or the
// server is too old to know the route).
func (r *basesReporter) maybe(ctx context.Context, now time.Time, collect func() []api.BaseReport, put func(context.Context, []api.BaseReport) error) error {
	if !r.unsupAt.IsZero() && now.Sub(r.unsupAt) < basesUnsupported {
		return nil
	}
	if !r.failedAt.IsZero() && now.Sub(r.failedAt) < basesRetry {
		return nil
	}
	b := collect()
	k := basesKey(b)
	if r.sentAt.IsZero() && len(b) == 0 {
		return nil // nothing to protect and nothing reported before
	}
	if !r.sentAt.IsZero() && k == r.key && now.Sub(r.sentAt) < basesRefresh {
		return nil
	}
	if err := put(ctx, b); err != nil {
		if api.IsBasesUnsupported(err) {
			r.unsupAt = now
			return nil
		}
		r.failedAt = now
		return err
	}
	r.unsupAt, r.failedAt = time.Time{}, time.Time{}
	r.key, r.sentAt = k, now
	return nil
}
