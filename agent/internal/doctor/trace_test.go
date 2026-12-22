package doctor

import (
	"context"
	"net/http/httptrace"
)

func traceOf(ctx context.Context) *httptrace.ClientTrace { return httptrace.ContextClientTrace(ctx) }
