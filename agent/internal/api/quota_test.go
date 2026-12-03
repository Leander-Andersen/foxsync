package api

import (
	"strings"
	"testing"
)

func TestQuotaError(t *testing.T) {
	ae := parseErr(429, []byte(`{"error":"quota_exceeded","quota":"storage_bytes","limit":20000000000,"used":19900000000}`))
	if got, ok := AsQuota(ae); !ok || got.Quota != "storage_bytes" {
		t.Fatalf("not recognised: %+v", ae)
	}
	want := "Storage quota reached: 19.9 GB of 20 GB. Delete old profiles or ask the administrator."
	if ae.Error() != want {
		t.Errorf("message %q", ae.Error())
	}
	ce := parseErr(429, []byte(`{"error":"quota_exceeded","quota":"commits_per_day","limit":2000,"used":2000,"retry_after":7200}`))
	if !strings.Contains(ce.Error(), "2000 syncs today") || !strings.Contains(ce.Error(), "2 hours") {
		t.Errorf("message %q", ce.Error())
	}
	if _, ok := AsQuota(parseErr(429, []byte(`{"error":"rate_limited"}`))); ok {
		t.Error("another 429 is not a quota refusal")
	}
	for n, w := range map[int64]string{0: "0 B", 999: "999 B", 1500: "1.5 kB", 340_000_000: "340 MB", 20_000_000_000: "20 GB"} {
		if got := FormatBytes(n); got != w {
			t.Errorf("FormatBytes(%d)=%q want %q", n, got, w)
		}
	}
	u := UsageOf([]byte(`{"account":{"usage":{"storage_bytes_used":5000000,"storage_bytes_limit":20000000000,"commits_today":3,"commits_per_day_limit":2000}}}`))
	if u == nil || u.Line() != "usage: storage 5 MB of 20 GB, 3 of 2000 syncs today" {
		t.Errorf("usage line: %+v", u)
	}
	if UsageOf([]byte(`{"account":{}}`)) != nil {
		t.Error("no usage from an old server")
	}
}
