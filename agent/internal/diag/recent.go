package diag

// Recent is the events and steps between two moments (unix seconds) that this computer holds: what waits to be sent.
// They are made of fixed words and numbers only, and are empty while diagnostics are off.
func (r *Recorder) Recent(from, to int64) []any {
	var out []any
	c := r.cache()
	for _, e := range r.queue(c).Events {
		if e.Time >= from && e.Time <= to {
			ev := e.Event
			ev.ID = 0
			out = append(out, ev)
		}
	}
	for _, s := range r.steps(c).Steps {
		if s.Time >= from && s.Time <= to {
			s.ID, s.Run = 0, 0
			out = append(out, s)
		}
	}
	return out
}
