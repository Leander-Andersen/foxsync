package engine

import (
	"context"
	"encoding/json"
	"time"

	"foxsync/internal/merge"
	"foxsync/internal/snapshot"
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

// needsYou is THE definition of what the Conflicts view lists under "Needs you" and what the badge counts: the open
// entries of the manifest that are not the owner's recorded decisions and are not auto-resolved by this computer's rules
// (those are history). Entries that cannot be swapped count too: the list shows them.
func needsYou(man *snapshot.Manifest, rules map[string]string) []snapshot.ConflictEntry {
	var out []snapshot.ConflictEntry
	for _, c := range merge.DropDecided(man.Conflicts, man.Decided) {
		if c.Decided() || entryAuto(c, rules) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// conflictsOf returns the number of "Needs you" entries (needsYou) of the manifest of snapshot head. A snapshot's
// manifest never changes, so the answer is remembered by id (PF-4).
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
	act := len(needsYou(man, rules))
	e.ks.conflicts[ck] = act
	e.ks.mu.Unlock()
	return act, true
}
