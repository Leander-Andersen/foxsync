package engine

import (
	"errors"
	"testing"
)

// A failed round records nothing, a conflicted one only that the server was reached: neither counts as a round of the
// copy, which is what doctor measures waiting from.
func TestOnlyAGoodRoundIsRecorded(t *testing.T) {
	w := newFzWorld(t)
	e, m := w.d[0].e, w.d[0].m
	for name, c := range map[string]struct {
		o           SyncOutcome
		check, copy bool
	}{
		"failed":     {o: SyncOutcome{Mapping: m, Err: errors.New("no")}},
		"conflicted": {o: SyncOutcome{Mapping: m, Conflict: &ConflictError{}}, check: true},
		"good":       {o: SyncOutcome{Mapping: m}, check: true, copy: true},
	} {
		if err := e.St.SetTimes(0, "check/device", "sync/device", "sync/"+m.Key()); err != nil {
			t.Fatal(err)
		}
		e.noteSync(c.o)
		got := func(a, b string) bool { return e.St.Time(a, b) > 0 }
		if got("check", "device") != c.check || got("sync", m.Key()) != c.copy || got("sync", "device") != c.copy {
			t.Errorf("%s: check %v, copy %v, device %v", name, got("check", "device"), got("sync", m.Key()), got("sync", "device"))
		}
	}
}
