package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"foxsync/internal/api"
	"foxsync/internal/policy"
)

// Bringing back an earlier version of a whole profile ("Bring this version back"): a profile is saved in layers, the
// one all its browsers share and one per browser, and they are not always saved at the same moment. Every layer goes
// back to what it was at that moment: its newest version saved at or before it. A layer that had nothing then stays as
// it is. Each layer is made current like MakeCurrent does (nothing is deleted).

// BringBackResult says what was done.
type BringBackResult struct {
	// Layers that were set back.
	Layers []string `json:"layers"`
	// Kept: layers that were saved for the first time after that moment and stay as they are.
	Kept []string `json:"kept,omitempty"`
	// Waiting: a copy on this computer is open, so it gets the version when the browser closes.
	Waiting bool `json:"waiting,omitempty"`
}

// BringBack sets the profile lid back to what it was at the time at (unix ms, server time).
func (e *Engine) BringBack(ctx context.Context, lid string, at int64) (*BringBackResult, error) {
	if !api.ValidULID(lid) || at <= 0 {
		return nil, errors.New("invalid profile or time")
	}
	ms := slices.Clone(e.Cfg.Mappings)
	// what this computer has not sent yet goes up first, so that it stays in the list; best effort
	for _, m := range ms {
		if m.LogicalID == lid {
			if o := e.SyncProfile(ctx, m); o.Err != nil {
				e.warnf("before bringing a version back: %v", o.Err)
			}
		}
	}
	profiles, err := e.API.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(profiles, func(p api.Profile) bool { return p.ID == lid })
	if i < 0 {
		return nil, errors.New("that profile is not there any more")
	}
	var layers []string
	for name, head := range profiles[i].Heads {
		if head != nil {
			layers = append(layers, name)
		}
	}
	slices.Sort(layers)
	// the shared layer first
	slices.SortStableFunc(layers, func(a, b string) int {
		if a == policy.Common {
			return -1
		}
		if b == policy.Common {
			return 1
		}
		return 0
	})
	res := &BringBackResult{}
	targets := map[string]string{}
	// every version is found before anything is changed
	for _, l := range layers {
		sid, current, err := e.versionAt(ctx, lid, l, at)
		if err != nil {
			return nil, err
		}
		switch {
		case sid == "":
			res.Kept = append(res.Kept, l)
		case !current:
			targets[l] = sid
		}
	}
	for _, l := range layers {
		if sid := targets[l]; sid != "" {
			if _, err := e.makeCurrent(ctx, lid, l, sid); err != nil {
				if len(res.Layers) > 0 {
					return nil, fmt.Errorf("only a part of that version was brought back; try again: %w", err)
				}
				return nil, err
			}
			res.Layers = append(res.Layers, l)
		}
	}
	for _, m := range ms {
		if m.LogicalID == lid {
			o := e.SyncProfile(ctx, m)
			if o.Err != nil {
				e.warnf("after bringing a version back: %v", o.Err)
			}
			if in, _ := inUse(m.Path); in {
				res.Waiting = true
			}
		}
	}
	return res, nil
}

// versionAt is the newest version of a layer saved at or before at ("" = none), and whether it is the current one.
func (e *Engine) versionAt(ctx context.Context, lid, layer string, at int64) (sid string, current bool, err error) {
	before := ""
	for {
		page, err := e.API.SnapshotsPage(ctx, lid, layer, before, 200)
		if err != nil {
			return "", false, err
		}
		for _, s := range page.Snapshots {
			if s.CreatedAt <= at {
				return s.ID, page.Head != nil && *page.Head == s.ID, nil
			}
		}
		if page.NextBefore == nil {
			return "", false, nil
		}
		before = *page.NextBefore
	}
}
