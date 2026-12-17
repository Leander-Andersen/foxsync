package engine

import (
	"context"
	"encoding/json"
	"time"
)

// HeadMaxAge is how old the heads of the last profile list (RefreshKeys, once a minute in the daemon)
// may be for HeadCached to answer from it instead of asking the server.
const HeadMaxAge = 2 * time.Minute

// cachedHead returns the layer head from the last /api/profiles answer when that answer is younger
// than maxAge.
func (e *Engine) cachedHead(pid, layer string, maxAge time.Duration) (string, bool) {
	e.ks.mu.Lock()
	defer e.ks.mu.Unlock()
	if e.ks.heads == nil || time.Since(e.ks.listedAt) > maxAge {
		return "", false
	}
	h, ok := e.ks.heads[pid][layer]
	return h, ok
}

// HeadCached is API.Head for polling: it uses the heads the periodic profile list already
// returned (PF-4) and asks the server only when that list is older than maxAge or does not
// know the layer. Never use it where a stale head would matter (commit, restore).
func (e *Engine) HeadCached(ctx context.Context, pid, layer string, maxAge time.Duration) (string, error) {
	if h, ok := e.cachedHead(pid, layer, maxAge); ok {
		return h, nil
	}
	return e.API.Head(ctx, pid, layer)
}

// conflictsOf returns the number of conflict entries of the manifest of snapshot head that can be acted on
// (swapped; see swappable). Entries of a kind that cannot be swapped are only informational: the GUI still lists
// them for dismissing, but they are not counted as "needs attention". A snapshot's manifest never changes, so the
// answer is remembered by id (PF-4).
func (e *Engine) conflictsOf(ctx context.Context, lid, layer, head string) (int, bool) {
	rules := e.St.LoadConflictRules()
	rk, _ := json.Marshal(rules) // the answer depends on this computer's rules
	ck := head + "|" + string(rk)
	e.ks.mu.Lock()
	n, ok := e.ks.conflicts[ck]
	e.ks.mu.Unlock()
	if ok {
		return n, true
	}
	_, _, man, err := e.LoadHeadManifest(ctx, lid, layer, head) // identity and rollback checks (DESIGN section 31)
	if err != nil {
		return 0, false
	}
	e.ks.mu.Lock()
	if e.ks.conflicts == nil || len(e.ks.conflicts) > 64 {
		e.ks.conflicts = map[string]int{}
	}
	act := 0
	for _, c := range man.Conflicts {
		if !c.Decided() && swappable(c) && !entryAuto(c, rules) { // auto-resolved entries are history, not something the owner has to do
			act++
		}
	}
	e.ks.conflicts[ck] = act
	e.ks.mu.Unlock()
	return act, true
}
