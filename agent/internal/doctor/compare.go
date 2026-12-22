package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/engine"
	"foxsync/internal/state"
)

// comparison is one linked profile folder compared with what was last synced (engine.CompareProfile, the comparison of
// `foxsync status --changes`). err: it could not be done, so nothing is known about the folder.
type comparison struct {
	layers map[string]engine.LocalState
	err    error
}

// compare stages a private copy of the profile under a temporary folder of its own, which is removed again whatever
// happens, and compares it. Nothing under the data folder or in the profile is written.
func (r *run) compare(ctx context.Context, cfg *state.Config, s *session, m state.Mapping) comparison {
	e := r.env
	var keyID string
	for _, p := range s.profiles {
		if p.ID == m.LogicalID {
			keyID = p.KeyID
		}
	}
	mk, ok := s.ring[keyID]
	if !ok {
		return comparison{err: errors.New("this computer does not have the profile's encryption key")}
	}
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		return comparison{err: err}
	}
	tmp, err := os.MkdirTemp(e.TempDir, "foxsync-doctor-") // 0700
	if err != nil {
		return comparison{err: err}
	}
	defer os.RemoveAll(tmp)
	if e.Progress != nil {
		fmt.Fprintf(e.Progress, "Comparing %s with what was last synced...\n", familyTitle(m))
	}
	cctx, cancel := context.WithTimeout(ctx, e.CompareTimeout)
	defer cancel()
	layers, err := engine.NewReadOnly(e.St, cfg, s.client, s.policy, tmp).CompareProfile(cctx, m, keys)
	switch {
	case ctx.Err() != nil:
		return comparison{err: errors.New("doctor was interrupted")}
	case errors.Is(cctx.Err(), context.DeadlineExceeded):
		return comparison{err: fmt.Errorf("comparing it took more than %s", e.CompareTimeout.Round(time.Second))}
	}
	return comparison{layers: layers, err: err}
}
