package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/discover"
	"foxsync/internal/engine"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// comparison is one linked profile folder compared with what was last synced (engine.CompareProfile, the comparison of
// `foxsync status --changes`). err: it could not be done, so nothing is known about the folder.
type comparison struct {
	layers   map[string]engine.LocalState
	warnings []string // of the staging: what is not synced as it is
	notes    []string // of the staging: what is never synced, which is nothing wrong
	err      error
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
	removeLeftovers(e.TempDir, e.Now())
	if need := stagingNeed(m, s.policy); need > 0 {
		if free, ok := e.FreeSpace(tempDir(e.TempDir)); ok && free < need {
			return comparison{err: fmt.Errorf("the folder for temporary files has %d MB free and the copy needs up to %d MB", free>>20, need>>20)}
		}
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
	layers, warnings, notes, err := engine.NewReadOnly(e.St, cfg, s.client, s.policy, tmp).CompareProfile(cctx, m, keys)
	switch {
	case ctx.Err() != nil:
		return comparison{err: errors.New("doctor was interrupted")}
	case errors.Is(cctx.Err(), context.DeadlineExceeded):
		return comparison{err: fmt.Errorf("comparing it took more than %s", e.CompareTimeout.Round(time.Second))}
	}
	return comparison{layers: layers, warnings: warnings, notes: notes, err: err}
}

func tempDir(dir string) string {
	if dir == "" {
		return os.TempDir()
	}
	return dir
}

// stagingNeed is how much room comparing the profile can take: a copy of everything the staging copies, a second one of the
// largest file while a database is rewritten, and some slack. 0: the folder cannot be walked (the comparison says why).
func stagingNeed(m state.Mapping, pol *policy.Policy) int64 {
	walk := snapshot.Walk
	if discover.IsChromium(m.Family) {
		walk = snapshot.WalkChromium
	}
	var total, largest int64
	copies := snapshot.Copies(m.Path, pol)
	err := walk(m.Path, pol, func(rel, _ string, fi fs.FileInfo, _ policy.Result) error {
		if !copies(rel, fi.Size()) {
			return nil
		}
		total += fi.Size()
		largest = max(largest, fi.Size())
		return nil
	})
	if err != nil {
		return 0
	}
	return total + 2*largest + 64<<20
}

// removeLeftovers removes the copies a killed doctor of this user left behind.
func removeLeftovers(dir string, now time.Time) {
	entries, err := os.ReadDir(tempDir(dir))
	if err != nil {
		return
	}
	for _, x := range entries {
		if !x.IsDir() || !strings.HasPrefix(x.Name(), "foxsync-doctor-") {
			continue
		}
		if fi, err := x.Info(); err == nil && ownedByUser(fi) && now.Sub(fi.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(tempDir(dir), x.Name()))
		}
	}
}
