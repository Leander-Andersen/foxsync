package engine

import "foxsync/internal/state"

// noteAligned records that the profile has gone through the settings map once (DESIGN section 119).
func (e *Engine) noteAligned(m state.Mapping) {
	if !e.freshMapping(m).Mapped {
		e.changeMapping(m.Path, func(x *state.Mapping) { x.Mapped = true })
	}
}
