package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/snapshot"
)

// Authenticated manifests (DESIGN section 31). The decrypted manifest names the synced profile and layer it belongs to and
// carries a generation counter. Readers check the identity against what THEY asked for (never against the snapshot row
// the server returns), refuse a layer head whose generation is below the highest this device has seen, and refuse a
// version 1 head once a version 2 manifest was seen for the same (profile, layer).

// RollbackError says the server offered, as the current head of a layer, a snapshot older than one this device has
// already seen. Nothing is pulled, pushed or applied for that layer.
type RollbackError struct {
	ProfileID, Layer string
	Got, Seen        int64
	Version1         bool // a version 1 manifest after a version 2 one was seen
}

func (e *RollbackError) Error() string {
	if e.Version1 {
		return fmt.Sprintf("the server offered an old-format snapshot as the current %s snapshot, but this device already saw a newer one. It was refused (update foxsync on the other computers, or the server rolled the profile back)", e.Layer)
	}
	return fmt.Sprintf("the server offered an older snapshot as current: the %s layer is at generation %d, but this device already saw generation %d. It was refused, nothing was changed (to go back to an old version on purpose, restore that snapshot from the history)", e.Layer, e.Got, e.Seen)
}

// IsRollback reports a *RollbackError.
func IsRollback(err error) (*RollbackError, bool) {
	var re *RollbackError
	if errors.As(err, &re) {
		return re, true
	}
	return nil, false
}

// LoadManifest fetches a snapshot's manifest of (lid, layer): the snapshot row, the raw plaintext manifest bytes and the
// parsed manifest. It is for snapshots that are not being taken as the layer's current head (a base, a history entry, a
// snapshot the owner chose to restore); see LoadHeadManifest.
func (e *Engine) LoadManifest(ctx context.Context, lid, layer, sid string) (*api.Snapshot, []byte, *snapshot.Manifest, error) {
	return e.loadManifest(ctx, lid, layer, sid, false)
}

// LoadHeadManifest is LoadManifest for the snapshot the server reports as the current head of (lid, layer): it also
// refuses a head older than one already seen.
func (e *Engine) LoadHeadManifest(ctx context.Context, lid, layer, sid string) (*api.Snapshot, []byte, *snapshot.Manifest, error) {
	return e.loadManifest(ctx, lid, layer, sid, true)
}

func (e *Engine) loadManifest(ctx context.Context, lid, layer, sid string, head bool) (*api.Snapshot, []byte, *snapshot.Manifest, error) {
	s, err := e.API.GetSnapshot(ctx, sid)
	if err != nil {
		return nil, nil, nil, err
	}
	raw, err := e.blob(ctx, s.ManifestBlob)
	if err != nil {
		return nil, nil, nil, err
	}
	m, err := snapshot.ParseManifest(raw)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := m.CheckIdentity(lid, layer); err != nil {
		return nil, nil, nil, err
	}
	seen := e.St.SeenGen(lid, layer)
	if head {
		switch {
		case m.V < 2 && seen > 0:
			return nil, nil, nil, &RollbackError{ProfileID: lid, Layer: layer, Seen: seen, Version1: true}
		case m.V >= 2 && m.Gen < seen:
			return nil, nil, nil, &RollbackError{ProfileID: lid, Layer: layer, Got: m.Gen, Seen: seen}
		}
	}
	if m.V >= 2 {
		if err := e.St.NoteGen(lid, layer, m.Gen); err != nil {
			return nil, nil, nil, err
		}
	}
	return s, raw, m, nil
}

// stamp gives a manifest about to be committed its version 2 identity: this profile and layer, its parent snapshot and a
// generation above its parents' and above anything this device has seen for the layer.
func (e *Engine) stamp(man *snapshot.Manifest, lid, layer, parent string, parentGens ...int64) {
	man.Stamp(lid, layer, parent, parentGens, e.St.SeenGen(lid, layer), time.Now().Unix())
}

// noteCommitted records the generation of a manifest this device committed.
func (e *Engine) noteCommitted(lid, layer string, man *snapshot.Manifest) {
	if man.V >= 2 {
		_ = e.St.NoteGen(lid, layer, man.Gen)
	}
}

// sealManifest encrypts a manifest for upload after checking it reads back: a snapshot that ParseManifest refuses
// would make the layer unreadable on every computer (each pull and push loads it), so it is never uploaded.
func (e *Engine) sealManifest(raw []byte) ([]byte, error) {
	if _, err := snapshot.ParseManifest(raw); err != nil {
		return nil, fmt.Errorf("this snapshot would be unreadable, so it was not uploaded (please report this): %w", err)
	}
	return e.Keys.SealBlob(raw)
}

// putManifest uploads a (stamped) manifest blob unless the server has it, and returns its blob id.
func (e *Engine) putManifest(ctx context.Context, raw []byte) (string, error) {
	manID := e.Keys.BlobID(raw)
	missing, err := e.API.BlobsMissing(ctx, []string{manID})
	if err != nil {
		return "", err
	}
	if missing[manID] {
		ct, err := e.sealManifest(raw)
		if err != nil {
			return "", err
		}
		if err := e.API.PutBlob(ctx, manID, ct); err != nil {
			return "", fmt.Errorf("upload manifest: %w", err)
		}
	}
	return manID, nil
}
