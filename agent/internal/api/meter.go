package api

import (
	"context"
	"sync/atomic"
)

// Meter adds up where the time of a sync goes, for the detailed diagnostics (DESIGN section 101): numbers only.
// Times are in nanoseconds. Sealing runs side by side, so Encrypt can exceed the time that passed.
type Meter struct {
	Server, Transfer, Encrypt atomic.Int64
	Requests, Bytes, Parallel atomic.Int64
}

type meterKey struct{}

// WithMeter makes the requests made with ctx count into m.
func WithMeter(ctx context.Context, m *Meter) context.Context {
	return context.WithValue(ctx, meterKey{}, m)
}

// MeterOf is the meter of ctx, or nil.
func MeterOf(ctx context.Context) *Meter {
	m, _ := ctx.Value(meterKey{}).(*Meter)
	return m
}

// blob counts one upload or download request of n bytes.
func blob(ctx context.Context, n int) {
	if m := MeterOf(ctx); m != nil {
		m.Requests.Add(1)
		m.Bytes.Add(int64(n))
	}
}
