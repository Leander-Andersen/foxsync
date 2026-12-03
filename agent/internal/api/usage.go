package api

import (
	"encoding/json"
	"fmt"
)

// Usage is the account's use of its limits (account.usage of the overview, DESIGN section 32).
type Usage struct {
	StorageUsed        int64 `json:"storage_bytes_used"`
	StorageLimit       int64 `json:"storage_bytes_limit"`
	StorageOverridden  bool  `json:"storage_bytes_overridden"`
	CommitsToday       int64 `json:"commits_today"`
	CommitsPerDayLimit int64 `json:"commits_per_day_limit"`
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
