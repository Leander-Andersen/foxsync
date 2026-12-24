package engine

import (
	"context"
	"errors"
	"math/rand"
	"time"

	"foxsync/internal/api"
)

// Retries of a single blob (PF-7); a PUT of a content-addressed blob is idempotent.

// BlobRetryDelays are the pauses before the 2nd, 3rd... attempt of one PUT (about +-25 % jitter).
// Replaced in tests.
var BlobRetryDelays = []time.Duration{time.Second, 3 * time.Second, 8 * time.Second}

// transientErr: worth another attempt after the HTTP client's own network retries: a 5xx or 429
// answer. A cancelled context or a definite refusal (4xx) never is.
func transientErr(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	var ae *api.APIError
	if _, quota := api.AsQuota(err); quota {
		return false // a quota refusal does not go away by trying again within seconds
	}
	return errors.As(err, &ae) && (ae.Status >= 500 || ae.Status == 429)
}

func (e *Engine) putBlobRetry(ctx context.Context, id string, ct []byte) error {
	return retryTransient(ctx, func() error { return e.API.PutBlob(ctx, id, ct) })
}

// retryTransient runs f, repeating it after the BlobRetryDelays while it fails transiently.
func retryTransient(ctx context.Context, f func() error) error {
	var err error
	for i := 0; ; i++ {
		if err = f(); err == nil || i >= len(BlobRetryDelays) || !transientErr(ctx, err) {
			return err
		}
		d := BlobRetryDelays[i]
		d += time.Duration(float64(d) * (rand.Float64()*0.5 - 0.25))
		select {
		case <-ctx.Done():
			return err
		case <-time.After(d):
		}
	}
}
