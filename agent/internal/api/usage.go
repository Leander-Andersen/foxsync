package api

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Usage is the account's use of its limits (account.usage of the overview, DESIGN section 32).
type Usage struct {
	StorageUsed        int64 `json:"storage_bytes_used"`
	StorageLimit       int64 `json:"storage_bytes_limit"`
	StorageOverridden  bool  `json:"storage_bytes_overridden"`
	CommitsToday       int64 `json:"commits_today"`
	CommitsPerDayLimit int64 `json:"commits_per_day_limit"`
	// Retention is the backup retention in force for the account (DESIGN section 34). Read-only here: it is edited
	// by the administrator in the web app. Nil when the server is older than 0.9.0.
	Retention *Retention `json:"retention"`
}

// Retention holds the Proxmox-style keep-* rules; 0 means the rule is off.
type Retention struct {
	Rules struct {
		Last    int `json:"keep_last"`
		Hourly  int `json:"keep_hourly"`
		Daily   int `json:"keep_daily"`
		Weekly  int `json:"keep_weekly"`
		Monthly int `json:"keep_monthly"`
		Yearly  int `json:"keep_yearly"`
	} `json:"rules"`
	Overridden bool `json:"rules_overridden"`
}

// Line is the one-line summary `foxsync status` prints under the usage line.
func (r *Retention) Line(limit int64) string {
	var parts []string
	for _, p := range []struct {
		n    int
		name string
	}{{r.Rules.Last, "last"}, {r.Rules.Hourly, "hourly"}, {r.Rules.Daily, "daily"}, {r.Rules.Weekly, "weekly"}, {r.Rules.Monthly, "monthly"}, {r.Rules.Yearly, "yearly"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", p.name, p.n))
		}
	}
	rules := "keep everything (no rules)"
	if len(parts) > 0 {
		rules = "keep " + strings.Join(parts, ", ")
	}
	who := "environment default"
	if r.Overridden {
		who = "set for this account"
	}
	s := fmt.Sprintf("retention: %s (%s)", rules, who)
	if limit > 0 {
		s += fmt.Sprintf("; oldest history is pruned above %s", FormatBytes(limit))
	}
	return s
}

// UsageOf reads account.usage from the raw overview JSON; nil when the server did not send it (an older Worker).
func UsageOf(overview []byte) *Usage {
	var o struct {
		Account struct {
			Usage *Usage `json:"usage"`
		} `json:"account"`
	}
	if json.Unmarshal(overview, &o) != nil || o.Account.Usage == nil || o.Account.Usage.StorageLimit <= 0 {
		return nil
	}
	return o.Account.Usage
}

// Line is the one-line summary `foxsync status` prints.
func (u *Usage) Line() string {
	s := fmt.Sprintf("usage: storage %s of %s", FormatBytes(u.StorageUsed), FormatBytes(u.StorageLimit))
	if u.CommitsPerDayLimit > 0 {
		s += fmt.Sprintf(", %d of %d syncs today", u.CommitsToday, u.CommitsPerDayLimit)
	}
	return s
}
