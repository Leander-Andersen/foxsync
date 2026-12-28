package engine

import (
	"maps"
	"slices"
	"time"

	"foxsync/internal/chromium"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

const (
	dayMicros = int64(24*time.Hour) / 1000
	// a visit is taken for deleted only when the browser cannot have forgotten it by age: it forgets after 90 days
	deletedDays = 80
)

// maxMarks bounds the marks a synced profile holds (8 bytes each). Over it the oldest days are dropped, and no visit of
// those days is added anywhere any more.
var maxMarks = 100_000

func chromeDay(t int64) int64 { return t / dayMicros }

// boundMarks drops marks nobody can need (their visits are too old to be added) and keeps the rest within maxMarks.
func boundMarks(h *snapshot.HistoryShared, now time.Time) {
	oldest := chromeDay(historySince(now))
	if h.Floor < oldest {
		h.Floor = 0
	}
	maps.DeleteFunc(h.Gone, func(_ uint64, d int64) bool { return d < max(oldest, h.Floor) })
	if len(h.Gone) <= maxMarks {
		return
	}
	days := slices.Sorted(maps.Values(h.Gone))
	h.Floor = days[len(days)-maxMarks-1] + 1
	maps.DeleteFunc(h.Gone, func(_ uint64, d int64) bool { return d < h.Floor })
}

// knownHistory is what this computer knows of the marks and the floor.
func (e *Engine) knownHistory(m state.Mapping, rec state.OtherHistory) (snapshot.HistoryShared, error) {
	h := snapshot.HistoryShared{Floor: rec.Floor, Gone: map[uint64]int64{}}
	gone, err := e.St.GoneVisits(m.Key())
	for k, t := range gone {
		h.Gone[k] = chromeDay(t)
	}
	return h, err
}

// keepHistory adds other to what this computer knows and writes it down.
func (e *Engine) keepHistory(m state.Mapping, rec *state.OtherHistory, known *snapshot.HistoryShared, other snapshot.HistoryShared) error {
	n, floor := len(known.Gone), rec.Floor
	maps.Copy(known.Gone, other.Gone)
	known.Floor = max(known.Floor, other.Floor)
	boundMarks(known, time.Now())
	if len(known.Gone) == n && known.Floor == floor {
		return nil // only ever grows or is cut at the floor, so the same size and floor is the same content
	}
	gone := make(map[uint64]int64, len(known.Gone))
	for k, d := range known.Gone {
		gone[k] = d * dayMicros
	}
	rec.Floor = known.Floor
	if err := e.St.SetGoneVisits(m.Key(), gone); err != nil {
		return err
	}
	return e.St.SetOtherHistory(m.Key(), *rec)
}

// historySet puts this computer's part into the shared layer it is about to send: every mark it knows together with the
// base's, and the choice. An older foxsync drops all of it; the next send of a computer that knows puts it back.
func (e *Engine) historySet(m state.Mapping, st *snapshot.Staged, man, baseM *snapshot.Manifest) {
	var base snapshot.HistoryShared
	if baseM != nil {
		base = snapshot.ReadHistoryShared(baseM.Prefs)
	}
	rec, err := e.St.OtherHistory(m.Key())
	var known snapshot.HistoryShared
	if err == nil {
		known, err = e.knownHistory(m, rec)
	}
	if err == nil {
		err = e.keepHistory(m, &rec, &known, base)
	}
	if err != nil {
		e.warnf("the record of this profile's history cannot be kept, the shared one stays: %v", err)
		snapshot.SetHistoryShared(man, base)
		return
	}
	known.Choice = rec.Want
	if known.Choice == "" {
		known.Choice = base.Choice
	}
	if known.Choice == "" {
		known.Choice = rec.Choice
	}
	snapshot.SetHistoryShared(man, known)
	st.HistoryChoice = known.Choice
}

// commitHistory: the choice made here has been sent.
func (e *Engine) commitHistory(m state.Mapping, st *snapshot.Staged) {
	rec, err := e.St.OtherHistory(m.Key())
	if err != nil || rec.Want == "" || rec.Want != st.HistoryChoice {
		return
	}
	rec.Choice, rec.Want = rec.Want, ""
	if err := e.St.SetOtherHistory(m.Key(), rec); err != nil {
		e.warnf("the history choice could not be kept: %v", err)
	}
}

// noteHistory takes in an applied shared layer.
func (e *Engine) noteHistory(m state.Mapping, man *snapshot.Manifest) {
	got := snapshot.ReadHistoryShared(man.Prefs)
	rec, err := e.St.OtherHistory(m.Key())
	if err != nil || (got.Choice == "" && got.Floor == 0 && len(got.Gone) == 0) {
		return
	}
	known, err := e.knownHistory(m, rec)
	if err == nil {
		if got.Choice != "" && got.Choice != rec.Choice {
			if got.Choice == "on" {
				rec.Heads = nil // everything is looked at again
			}
			rec.Choice, rec.Note = got.Choice, ""
			err = e.St.SetOtherHistory(m.Key(), rec)
		}
		if err == nil {
			err = e.keepHistory(m, &rec, &known, got)
		}
	}
	if err != nil {
		e.warnf("the record of this profile's history could not be kept: %v", err)
	}
}

// deletedSince is the time from which a visit that is gone was deleted, not forgotten by the browser.
func deletedSince(now time.Time) int64 { return chromium.ChromeTime(now.Unix() - deletedDays*24*3600) }
