package engine

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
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
}

func (s *engStore) ID(pt []byte) string { return s.e.Keys.BlobID(pt) }
func (s *engStore) Get(id string) ([]byte, error) {
	if r, ok := s.refs[id]; ok {
		if b, err := r.Read(); err == nil && s.e.Keys.BlobID(b) == id {
			return b, nil
		}
	}
	return s.e.blob(s.ctx, id)
}

func (t *ThreeWay) Resolve(ctx context.Context, e *Engine, c Conflict) (string, error) {
	if (c.Base == "" && !t.AllowNoBase) || c.RemoteHead == "" {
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
	if c.Base != "" {
		var err error
		if _, _, baseM, err = e.LoadManifest(ctx, c.ProfileID, c.Layer, c.Base); err != nil {
			return "", fmt.Errorf("load base: %w", err)
		}
	}
	remote := c.RemoteHead
	rules := e.St.LoadConflictRules()
	for i := 0; i < attempts; i++ {
		_, rraw, remoteM, err := e.LoadHeadManifest(ctx, c.ProfileID, c.Layer, remote)
		if err != nil {
			return "", fmt.Errorf("load remote head: %w", err)
		}
		res, err := merge.Merge(baseM, c.Local, remoteM, merge.Options{Store: st, Now: time.Now().Unix(), MaxChunk: crypt.ChunkSize, TmpDir: e.St.TmpDir(), Rules: rules, LocalAts: c.LocalAts, RemoteAt: remoteM.CreatedAt})
		if err != nil {
			return "", fmt.Errorf("merge: %w", err)
		}
		gens := []int64{remoteM.Gen}
		if baseM != nil {
			gens = append(gens, baseM.Gen)
		}
		e.stamp(res.Manifest, c.ProfileID, c.Layer, remote, gens...)
		raw, err := res.Manifest.Marshal()
		if err != nil {
			return "", err
		}
		if string(snapshot.Canonical(raw)) == string(snapshot.Canonical(rraw)) && len(res.New) == 0 {
			return remote, nil // the remote head already contains everything: nothing to commit
		}
		if err := e.uploadMerged(ctx, res, raw); err != nil {
			return "", err
		}
		manID := e.Keys.BlobID(raw)
		req := api.CommitReq{Base: &remote, ManifestBlob: manID, Size: res.Manifest.Size(), Blobs: append(res.Manifest.Blobs(), manID)}
		if c.Base != "" {
			b := c.Base
			req.MergeParent = &b
		}
		id, err := e.API.Commit(ctx, c.ProfileID, c.Layer, req)
		if err == nil {
			e.noteCommitted(c.ProfileID, c.Layer, res.Manifest)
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
	for id, pt := range res.NewBlobs {
		if !missing[id] {
			continue
		}
		ct, err := e.Keys.SealBlob(pt)
		if err != nil {
			return err
		}
		if err := e.putBlobRetry(ctx, id, ct); err != nil {
			return err
		}
	}
	if missing[manID] {
		ct, err := e.Keys.SealBlob(raw)
		if err != nil {
			return err
		}
		return e.putBlobRetry(ctx, manID, ct)
	}
	return nil
}
