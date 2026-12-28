package release

import (
	"context"
	"fmt"
)

// RepairInto puts the signed release of exactly version into dir: what a repair does. Files that already are that release's
// are left alone, and so is a newer install (InstallInto).
func (u *Updater) RepairInto(ctx context.Context, version, dir string) (*Result, error) {
	pub, err := u.key()
	if err != nil {
		return nil, err
	}
	if _, err := Compare(version, version); err != nil {
		return nil, err
	}
	if u.Before != nil {
		u.Before(ctx)
	}
	mb, err := u.get(ctx, "/agent/"+version+"/manifest.json", 64<<10)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest: %w", err)
	}
	sb, err := u.get(ctx, "/agent/"+version+"/manifest.json.sig", 4<<10)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest signature: %w", err)
	}
	if err := Verify(pub, mb, sb); err != nil {
		return nil, err
	}
	m, err := ParseManifest(mb)
	if err != nil {
		return nil, err
	}
	if m.Version != version {
		return nil, fmt.Errorf("%w (asked for %s, manifest %s)", ErrTargetMismatch, version, m.Version)
	}
	return u.InstallInto(ctx, m, dir)
}
