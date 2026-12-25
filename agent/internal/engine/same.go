package engine

import (
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// haveNow is what the profile holds of the layers that are about to be applied, so that only what differs is written and
// backed up (DESIGN section 87). Nil means write everything: when the owner asked for the synced version themself (o.seen is
// nil then, and nothing says that the profile is still what was staged), or when it cannot be worked out.
func (e *Engine) haveNow(m state.Mapping, o RestoreOpts, st *snapshot.Staged, applied map[string]string) map[string]*snapshot.Manifest {
	if o.seen == nil || o.Snapshot != "" || st == nil || isChromium(m) {
		return nil
	}
	have := map[string]*snapshot.Manifest{}
	for _, l := range layersOf(m) {
		if applied[l.Name] == "" {
			continue
		}
		man, _, err := snapshot.BuildLayer(st, l.Name, l.Target, e.Keys)
		if err != nil {
			return nil
		}
		have[l.Target] = man
	}
	return have
}

// backupRest saves what the first backup left out and the apply writes after all: the containers' numbers on this
// computer can make another file of what looked the same.
func (e *Engine) backupRest(m state.Mapping, before, now *snapshot.Same, withCommon bool) error {
	if before == nil {
		return nil
	}
	more := false
	for rel := range before.Files {
		more = more || before.LeftAlone(rel, withCommon) && !now.LeftAlone(rel, withCommon)
	}
	if !more {
		return nil
	}
	_, err := e.backupProfile(m, func(rel string) bool { return before.LeftAlone(rel, withCommon) && !now.LeftAlone(rel, withCommon) })
	return err
}
