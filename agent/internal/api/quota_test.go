package api

import (
	"strings"
	"testing"
)

func TestQuotaError(t *testing.T) {
	ae := parseErr(429, []byte(`{"error":"quota_exceeded","quota":"storage_bytes","limit":21474836480,"used":21367453491}`))
	if got, ok := AsQuota(ae); !ok || got.Quota != "storage_bytes" {
		t.Fatalf("not recognised: %+v", ae)
	}
	want := "Storage is full (19.9 GB of 20 GB). Delete profiles you no longer need and choose Delete now in the list of deleted profiles, or ask your administrator for more."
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
	for n, w := range map[int64]string{0: "0 B", 999: "999 B", 1536: "1.5 KB", 340 << 20: "340 MB", 20 << 30: "20 GB"} {
		if got := FormatBytes(n); got != w {
			t.Errorf("FormatBytes(%d)=%q want %q", n, got, w)
		}
	}
	u := UsageOf([]byte(`{"account":{"usage":{"storage_bytes_used":5242880,"storage_bytes_limit":21474836480,"commits_today":3,"commits_per_day_limit":2000}}}`))
	if u == nil || u.Line() != "usage: storage 5 MB of 20 GB, 3 of 2000 syncs today" {
		t.Errorf("usage line: %+v", u)
	}
	r := UsageOf([]byte(`{"account":{"usage":{"storage_bytes_limit":21474836480,"retention":{"rules":{"keep_last":10,"keep_hourly":0,"keep_daily":14,"keep_weekly":8,"keep_monthly":12,"keep_yearly":2},"rules_overridden":false}}}}`))
	if r == nil || r.Retention == nil {
		t.Fatal("retention not parsed")
	}
	if got, want := r.Retention.Line(r.StorageLimit), "retention: keep last 10, daily 14, weekly 8, monthly 12, yearly 2 (environment default); oldest history is pruned above 20 GB"; got != want {
		t.Errorf("retention line %q", got)
	}
	off := UsageOf([]byte(`{"account":{"usage":{"storage_bytes_limit":1,"retention":{"rules":{},"rules_overridden":true}}}}`))
	if got := off.Retention.Line(0); got != "retention: keep everything (no rules) (set for this account)" {
		t.Errorf("all-off line %q", got)
	}
	if UsageOf([]byte(`{"account":{}}`)) != nil {
		t.Error("no usage from an old server")
	}
}
