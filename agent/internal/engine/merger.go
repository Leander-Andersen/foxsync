package engine

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/merge"
	"foxsync/internal/snapshot"
)

// ThreeWay is the Merger that runs the 3-way merge engine (package merge) and commits the result
// with parent = remote head and merge_parent = this device's base snapshot.
//
// merge_parent: the local side of a merge is an uncommitted working state, so it has no snapshot
// id. The nearest honest answer is the snapshot the local changes were made on (the device's
// base): it is always a real snapshot, it shows in the history which line of changes was folded
// in, and it is null when the device never synced the layer (first merge). The server only
// format-checks it.
type ThreeWay struct {
	// AllowNoBase also merges a device that has never synced the layer (base == ""): a union of
	// both sides where differing values are conflicts. Off by default (plain push refuses).
	AllowNoBase bool
	// Attempts bounds the retries when the commit loses the race again (409).
	Attempts int
	// Sleep is replaced in tests.
	Sleep func(time.Duration)
}

func NewThreeWay() *ThreeWay { return &ThreeWay{Attempts: 8, Sleep: time.Sleep} }

type engStore struct {
	ctx  context.Context
	e    *Engine
	refs map[string]snapshot.ChunkRef
	err  error // the first content that could not be fetched for a reason that may pass (network, server error)
}

func (s *engStore) ID(pt []byte) string { return s.e.Keys.BlobID(pt) }
func (s *engStore) Get(id string) ([]byte, error) {
	if r, ok := s.refs[id]; ok {
		if b, err := r.Read(); err == nil && s.e.Keys.BlobID(b) == id {
			return b, nil
		}
	}
	b, err := s.e.blob(s.ctx, id)
	if err != nil && s.err == nil && !snapshotUnreadable(err) { // damaged or gone for good must not stop this layer forever
		s.err = err
	}
	return b, err
}

func (t *ThreeWay) Resolve(ctx context.Context, e *Engine, c Conflict) (string, error) {
	if (c.Base == "" && !t.AllowNoBase && !c.LostBase) || c.RemoteHead == "" {
		return "", ErrConflict
	}
	attempts := t.Attempts
	if attempts <= 0 {
		attempts = 8
	}
	sleep := t.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	refs := map[string]snapshot.ChunkRef{}
	for _, r := range c.Refs {
		refs[r.ID] = r
	}
	st := &engStore{ctx: ctx, e: e, refs: refs}
	var baseM *snapshot.Manifest
	if c.BaseM != nil {
		baseM = c.BaseM
	} else if c.Base != "" {
		var err error
		if _, _, baseM, err = e.LoadManifest(ctx, c.ProfileID, c.Layer, c.Base); err != nil {
			if !IsLostBase(err) {
				return "", fmt.Errorf("load base: %w", err)
			}
			e.noteLostBase(c.ProfileID, c.Layer, c.Base)
			baseM, c.Base = nil, "" // keep both sides, like a first transfer
		}
	}
	remote := c.RemoteHead
	rules := e.St.LoadConflictRules()
	for i := 0; i < attempts; i++ {
		_, rraw, remoteM, err := e.LoadHeadManifest(ctx, c.ProfileID, c.Layer, remote)
		if err != nil {
			return "", fmt.Errorf("load remote head: %w", err)
		}
		var serverAt int64 // when the server created the remote head: the latest any change of that side can be dated
		if sn, serr := e.API.GetSnapshot(ctx, remote); serr == nil {
			serverAt = sn.CreatedAt / 1000
		}
		e.prefetch(ctx, mergeNeeds(baseM, c.Local, remoteM, refs))
		res, err := merge.Merge(baseM, c.Local, remoteM, merge.Options{Store: st, Now: time.Now().Unix(), MaxChunk: crypt.ChunkSize, TmpDir: e.St.TmpDir(), Rules: rules, RemoteAt: remoteM.CreatedAt, RemoteServerAt: serverAt, ServerNow: api.ServerNow(), PlainContainers: e.plainContainers})
		if err != nil {
			return "", fmt.Errorf("merge: %w", err)
		}
		if st.err != nil {
			// The merge falls back to "one whole file wins" when it cannot read a file it merges by content (containers,
			// handlers, history). That is right for content that is gone, but a failed download would make up a conflict and
			// drop one side's entries: try the whole push again later instead.
			return "", fmt.Errorf("merge: read content: %w", st.err)
		}
		for _, n := range res.Notes {
			e.warnf("merge: %s", n)
		}
		if len(res.Renumber) > 0 {
			return "", &renumberedError{res.Renumber}
		}
		addListed(res, c.Listed)
		// what the head holds too keeps the head's file times, as in a push: a time alone is nothing to commit
		res.Manifest.Stabilise(remoteM)
		gens := []int64{remoteM.Gen}
		if baseM != nil {
			gens = append(gens, baseM.Gen)
		}
		e.stamp(res.Manifest, c.ProfileID, c.Layer, remote, gens...)
		raw, err := res.Manifest.Marshal()
		if err != nil {
			return "", err
		}
		// The remote head already has everything (the local changes lost, or were nothing new) and lists every decision
		// this merge made: committing would only stamp the same content again. A computer whose browser stays open keeps
		// its old base and would otherwise commit an identical snapshot every interval, each one forcing the others to
		// restore and back up.
		if nothingToCommit(raw, rraw, res.New) && !merge.HealsLists(res.Manifest, remoteM) {
			c.committed(res.Manifest)
			e.diagConflicts(res.New) // once, when the merge is done: a round that starts over finds them again
			return remote, nil
		}
		// the head's password manager entries, not this computer's or the base's: the head is what every agent compares with
		up, err := e.carryFrozen(ctx, res.Manifest, remoteM)
		if err != nil {
			return "", err
		}
		if raw, err = up.Marshal(); err != nil {
			return "", err
		}
		if err := e.uploadMerged(ctx, res, raw); err != nil {
			return "", err
		}
		manID := e.Keys.BlobID(raw)
		req := api.CommitReq{Base: &remote, ManifestBlob: manID, Size: up.Size(), Blobs: append(up.Blobs(), manID)}
		if c.Base != "" {
			b := c.Base
			req.MergeParent = &b
		}
		if c.Committing != nil {
			c.Committing(manID)
		}
		id, err := e.commit(ctx, c.ProfileID, c.Layer, req)
		if err == nil {
			e.noteCommitted(c.ProfileID, c.Layer, res.Manifest)
			c.committed(res.Manifest)
			e.diagConflicts(res.New)
			return id, nil
		}
		var ae *api.APIError
		if !errors.As(err, &ae) || ae.Status != 409 || ae.Head == nil {
			return "", err
		}
		remote = *ae.Head // somebody else committed meanwhile: merge again on top of it
		d := time.Duration(100*(1<<min(i, 6))) * time.Millisecond
		sleep(d/2 + time.Duration(rand.Int63n(int64(d))))
	}
	return "", fmt.Errorf("remote head kept moving; gave up after %d merge attempts (try again later)", attempts)
}

// entriesOf are the files of a manifest by a name that is the same in every manifest.
func entriesOf(m *snapshot.Manifest) map[string]snapshot.FileEntry {
	out := map[string]snapshot.FileEntry{}
	if m == nil {
		return out
	}
	for rel, f := range m.Files {
		out[rel] = f
	}
	for id, x := range m.Extensions {
		for k, f := range x.Storage {
			out[id+"\x00"+k] = f
		}
	}
	return out
}

// mergeNeeds are the chunks a merge may have to read: of the files that all three sides hold differently, what this
// computer does not have at hand.
func mergeNeeds(base, local, remote *snapshot.Manifest, refs map[string]snapshot.ChunkRef) []string {
	l, r := entriesOf(local), entriesOf(remote)
	b := entriesOf(base)
	var out []string
	for rel, x := range r {
		y, ok := l[rel]
		if !ok || slices.Equal(x.Chunks, y.Chunks) || slices.Equal(x.Chunks, b[rel].Chunks) || slices.Equal(y.Chunks, b[rel].Chunks) {
			continue
		}
		for _, id := range slices.Concat(x.Chunks, b[rel].Chunks) {
			if _, here := refs[id]; !here {
				out = append(out, id)
			}
		}
	}
	return out
}

// uploadMerged uploads the new blobs a merge created plus the merged manifest.
func (e *Engine) uploadMerged(ctx context.Context, res *merge.Result, raw []byte) error {
	manID := e.Keys.BlobID(raw)
	ids := []string{manID}
	for id := range res.NewBlobs {
		ids = append(ids, id)
	}
	missing, err := e.API.BlobsMissing(ctx, ids)
	if err != nil {
		return err
	}
	var fresh []string
	for id := range res.NewBlobs {
		if missing[id] {
			fresh = append(fresh, id)
		}
	}
	slices.Sort(fresh)
	if err := e.uploadBundles(ctx, len(fresh), func(i int) ([]api.Blob, error) {
		ct, err := e.Keys.SealBlob(res.NewBlobs[fresh[i]])
		return []api.Blob{{ID: fresh[i], Data: ct}}, err
	}); err != nil {
		return err
	}
	if missing[manID] {
		ct, err := e.sealManifest(raw)
		if err != nil {
			return err
		}
		return e.putBlobRetry(ctx, manID, ct)
	}
	return nil
}

// nothingToCommit: the merged content equals the remote head and the merge recorded nothing new (a decision that is
// only a repeat of one the head lists is already suppressed by the merge). A genuinely new losing value is an entry,
// so it is committed even when the content is the head's.
func nothingToCommit(raw, remoteRaw []byte, fresh []snapshot.ConflictEntry) bool {
	return len(fresh) == 0 && string(snapshot.Canonical(raw)) == string(snapshot.Canonical(remoteRaw))
}

func (c Conflict) committed(man *snapshot.Manifest) {
	if c.Committed != nil {
		c.Committed(man)
	}
}
