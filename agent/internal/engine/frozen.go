package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"foxsync/internal/api"
	"foxsync/internal/snapshot"
)

// Frozen password manager entries (DESIGN section 61): snapshot.CarryFrozen puts them into a manifest; here is what
// needs the server.

// unreadableError marks a snapshot that cannot be read because of what it is: it does not decrypt or does not parse.
type unreadableError struct{ err error }

func (u *unreadableError) Error() string { return u.err.Error() }
func (u *unreadableError) Unwrap() error { return u.err }

// snapshotUnreadable says whether err proves that a snapshot can never be read: something of it is gone (the server's own
// 404, not one from a proxy or a broken deploy), or it does not decrypt or parse. A newer format is neither. A connection error, a timeout, a server error or a full disk proves nothing: an error like
// that must never be taken to mean that there is nothing in the snapshot.
func snapshotUnreadable(err error) bool {
	var newer *snapshot.NewerFormatError
	if errors.As(err, &newer) {
		return false
	}
	var u *unreadableError
	if errors.As(err, &u) {
		return true
	}
	var ae *api.APIError
	return errors.As(err, &ae) && ae.Status == 404 && (ae.Code == "snapshot_not_found" || ae.Code == "blob_not_found")
}

// loadParent reads a snapshot that a commit builds on. It returns nil without an error only when the snapshot is proven
// unreadable: then replacing it is the way out. Every other failure stops the commit.
func (e *Engine) loadParent(ctx context.Context, lid, layer, sid string) (*snapshot.Manifest, error) {
	_, _, m, err := e.LoadManifest(ctx, lid, layer, sid)
	if err == nil {
		return m, nil
	}
	if !snapshotUnreadable(err) {
		return nil, notRead(err)
	}
	e.warnf("snapshot %s cannot be read (%v); what it holds is not taken over", sid, err)
	return nil, nil
}

func notRead(err error) error {
	var newer *snapshot.NewerFormatError
	if errors.As(err, &newer) {
		return err // says itself what to do
	}
	return fmt.Errorf("the current version of this profile could not be read, so nothing was changed (it may hold add-on data that other computers still use); try again later: %w", err)
}

// carryFrozen is snapshot.CarryFrozen without the entries whose data the server no longer has: a commit that names them
// is refused (blob_not_owned), so this layer could never be committed again. Data this computer still has in its cache
// is uploaded again instead.
func (e *Engine) carryFrozen(ctx context.Context, man, parent *snapshot.Manifest) (*snapshot.Manifest, error) {
	up := man.CarryFrozen(parent)
	own := map[string]bool{}
	for _, id := range man.Blobs() {
		own[id] = true
	}
	var carried []string
	for _, id := range up.Blobs() {
		if !own[id] {
			carried = append(carried, id)
		}
	}
	if len(carried) == 0 {
		return up, nil
	}
	missing, err := e.API.BlobsMissing(ctx, carried)
	if err != nil {
		return nil, err
	}
	for id := range missing {
		if !missing[id] {
			delete(missing, id)
			continue
		}
		ct, err := os.ReadFile(e.cachePath(id))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if _, err := e.Keys.OpenBlob(id, ct); err != nil {
			continue
		}
		if err := e.putBlobRetry(ctx, id, ct); err != nil {
			return nil, fmt.Errorf("upload: %w", err)
		}
		delete(missing, id)
	}
	if len(missing) == 0 {
		return up, nil
	}
	rest, left := parent.WithoutFrozen(missing)
	e.warnf("the server no longer has some add-on data that was carried along for computers with an older foxsync, so it is left out from now on: %s", strings.Join(left, ", "))
	return man.CarryFrozen(rest), nil
}
