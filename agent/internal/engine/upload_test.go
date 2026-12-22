package engine

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"foxsync/internal/api"
)

// The pauses between the attempts of one upload are seconds in production; the tests keep the attempts, not the waiting.
func TestMain(m *testing.M) {
	BlobRetryDelays = []time.Duration{time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond}
	os.Exit(m.Run())
}

func TestRetryTransient(t *testing.T) {
	old := BlobRetryDelays
	BlobRetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { BlobRetryDelays = old }()
	ctx := context.Background()

	n := 0
	err := retryTransient(ctx, func() error {
		n++
		if n < 3 {
			return &api.APIError{Status: 503}
		}
		return nil
	})
	if err != nil || n != 3 {
		t.Fatalf("5xx twice then ok: err=%v attempts=%d", err, n)
	}

	n = 0
	err = retryTransient(ctx, func() error { n++; return &api.APIError{Status: 500} })
	if err == nil || n != 3 { // first try + 2 delays
		t.Fatalf("a persistent 500 must stop after the bounded retries: err=%v attempts=%d", err, n)
	}

	n = 0
	err = retryTransient(ctx, func() error { n++; return &api.APIError{Status: 409, Code: "blob_conflict"} })
	if err == nil || n != 1 {
		t.Fatalf("a 4xx must not be retried: attempts=%d", n)
	}

	n = 0
	err = retryTransient(ctx, func() error { n++; return errors.New("network down") })
	if n != 1 {
		t.Fatalf("network errors are retried inside the HTTP client, not again here: attempts=%d", n)
	}

	cctx, cancel := context.WithCancel(ctx)
	cancel()
	n = 0
	_ = retryTransient(cctx, func() error { n++; return &api.APIError{Status: 503} })
	if n != 1 {
		t.Fatalf("a cancelled context must not retry: attempts=%d", n)
	}
}
