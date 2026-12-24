package engine

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/merge"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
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

// headsAhead asks for the heads of all layers of a profile at the same time and at once, while the caller still does
// something else. The function it returns gives each answer out once and only while it is fresh; after that, and after
// an error, it asks again. A head that moved meanwhile is met by the commit, which names its parent.
func (e *Engine) headsAhead(ctx context.Context, m state.Mapping) func(layer string) (string, error) {
	type answer struct {
		head string
		err  error
		at   time.Time
	}
	asked := map[string]chan answer{}
	for _, l := range layersOf(m) {
		c := make(chan answer, 1)
		asked[l.Name] = c
		go func() {
			at := time.Now()
			head, err := e.API.Head(ctx, m.LogicalID, l.Name)
			c <- answer{head, err, at}
		}()
	}
	return func(layer string) (string, error) {
		if c := asked[layer]; c != nil {
			delete(asked, layer)
			if a := <-c; a.err == nil && time.Since(a.at) < headFresh {
				return a.head, nil
			}
		}
		return e.API.Head(ctx, m.LogicalID, layer)
	}
}

const headFresh = 3 * time.Second

// snapshotMemo remembers the snapshots looked up during one sync: a snapshot never changes, and a sync asks for the
// same few several times.
type snapshotMemo struct {
	mu sync.Mutex
	m  map[string]api.Snapshot
}

type snapshotMemoKey struct{}

func withSnapshotMemo(ctx context.Context) context.Context {
	if ctx.Value(snapshotMemoKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, snapshotMemoKey{}, &snapshotMemo{m: map[string]api.Snapshot{}})
}

func (e *Engine) getSnapshot(ctx context.Context, sid string) (*api.Snapshot, error) {
	memo, _ := ctx.Value(snapshotMemoKey{}).(*snapshotMemo)
	if memo == nil {
		return e.API.GetSnapshot(ctx, sid)
	}
	memo.mu.Lock()
	s, ok := memo.m[sid]
	memo.mu.Unlock()
	if ok {
		return &s, nil
	}
	got, err := e.API.GetSnapshot(ctx, sid)
	if err == nil {
		memo.mu.Lock()
		memo.m[sid] = *got
		memo.mu.Unlock()
	}
	return got, err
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
