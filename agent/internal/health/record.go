package health

import (
	"time"

	"foxsync/internal/diag"
	"foxsync/internal/state"
)

// NoteUpdate records how an update attempt of the running version went (nil: it worked, or there was nothing to do).
// Only a listed code is kept, never the error's text.
func NoteUpdate(st *state.State, running string, err error) {
	_ = st.UpdateHealth(func(n *state.HealthNote) {
		if err == nil {
			n.Update = nil
			return
		}
		why := word(diag.Classify(err))
		since := time.Now().UnixMilli()
		if n.Update != nil && n.Update.Running == running && n.Update.Why == why {
			since = n.Update.Since
		}
		n.Update = &state.UpdateFailure{Since: since, Why: why, Running: running}
	})
}

// NoteWaiting records whether a newer version is known and not installed.
func NoteWaiting(st *state.State, running string, waiting bool) {
	_ = st.UpdateHealth(func(n *state.HealthNote) {
		switch {
		case !waiting:
			n.UpdateWaitingSince, n.UpdateWaitingFor = 0, ""
		case n.UpdateWaitingSince == 0 || n.UpdateWaitingFor != running:
			n.UpdateWaitingSince, n.UpdateWaitingFor = time.Now().UnixMilli(), running
		}
	})
}
