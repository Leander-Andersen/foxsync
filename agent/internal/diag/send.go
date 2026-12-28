package diag

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"

	"foxsync/internal/api"
)

// Transport is the server's side of the module (*api.Client).
type Transport interface {
	DiagState(ctx context.Context) (*api.DiagState, error)
	DiagChoice(ctx context.Context, on, detailed bool) (*api.DiagState, error)
	DiagSend(ctx context.Context, answered int64, events []json.RawMessage) error
	DiagDecline(ctx context.Context) (*api.DiagState, error)
	DiagSteps(ctx context.Context, answered int64, steps []json.RawMessage) error
}

var errOtherServer = errors.New("this computer is connected to another server now")

// sameServer: a client made for another server than the configured one (it was changed meanwhile) is not used, or its
// answer would be taken for this server's.
func (r *Recorder) sameServer(t Transport) bool {
	c, ok := t.(*api.Client)
	if !ok {
		return true
	}
	u, err := api.ParseServer(r.server)
	return err == nil && c.Base != nil && u.String() == c.Base.String()
}

// Status is what the server and this computer know, for the app and the command line.
type Status struct {
	Available bool              `json:"available"` // the server has diagnostics
	ServerOn  bool              `json:"server_on"`
	Choice    string            `json:"choice"` // "on", "off" or "" (not answered)
	Queued    int               `json:"queued"`
	Sent      []json.RawMessage `json:"sent"`
	Levels    bool              `json:"levels"` // the server offers the detailed level
	// Level is "off", "errors", "detailed" or "" (not answered). DetailUntil and Asked are unix ms, 0 when not set.
	Level       string `json:"level"`
	DetailUntil int64  `json:"detail_until"`
	Asked       int64  `json:"detail_request"`
}

func (r *Recorder) status(c cache) Status {
	s := Status{Available: c.Available, ServerOn: c.ServerOn, Choice: c.Choice, Queued: r.Queued(), Sent: r.Sent()}
	s.Levels, s.Asked = c.Levels, c.DetailAsked
	switch {
	case c.detailed(r.now()):
		s.Level, s.DetailUntil = LevelDetailed, c.DetailUntil
	case c.Choice == Yes:
		s.Level = LevelErrors
	case c.Choice == No:
		s.Level = LevelOff
	}
	if s.Sent == nil {
		s.Sent = []json.RawMessage{}
	}
	return s
}

// Cached is the status without asking the server.
func (r *Recorder) Cached() Status { return r.status(r.cache()) }

// learn stores the server's answer. What was collected under another yes than the one that holds now is deleted.
func (r *Recorder) learn(st *api.DiagState, err error) (cache, error) {
	gone := err != nil && api.IsStatus(err, 404) // a server without the module
	if err != nil && !gone {
		return r.cache(), err
	}
	unlock, lerr := r.lock()
	if lerr != nil {
		return r.cache(), lerr
	}
	defer unlock()
	c := r.cache()
	was := c
	now := r.now().UnixMilli()
	c.Checked = now
	c.Available = !gone
	if gone {
		c.ServerOn, c.Choice, c.Answered = false, "", 0
		c.Levels, c.DetailUntil, c.DetailAsked = false, 0, 0
	} else {
		c.Levels, c.DetailUntil, c.DetailAsked = st.Levels, st.DetailUntil, st.DetailAsked
		c.ServerOn, c.Choice, c.Account, c.Answered = st.ServerOn, "", st.Account, 0
		if st.Choice == Yes || st.Choice == No {
			c.Choice, c.Answered = st.Choice, st.Answered
		}
	}
	if c.active() != was.active() || c.Account != was.Account || c.Answered != was.Answered {
		c.Since, c.Programs = now, nil
	}
	c.Since = min(c.Since, now)
	if q := r.queue(c); len(q.Events) == 0 {
		_ = os.Remove(r.path("queue.json"))
	}
	if q := r.steps(c); len(q.Steps) == 0 {
		_ = os.Remove(r.path("steps.json"))
	}
	if werr := r.write("state.json", c); werr != nil && !c.active() {
		_ = os.Remove(r.path("state.json")) // an old yes must not stay readable; removing works on a full disk
	}
	return c, nil
}

// Refresh asks the server. On a failure the cached status is returned with the error.
func (r *Recorder) Refresh(ctx context.Context, t Transport) (Status, error) {
	if !r.sameServer(t) {
		return r.Cached(), errOtherServer
	}
	c, err := r.learn(t.DiagState(ctx))
	return r.status(c), err
}

// Levels of an account. LevelErrors is a plain yes.
const (
	LevelOff      = "off"
	LevelErrors   = "errors"
	LevelDetailed = "detailed"
)

// ErrNoLevels: the server was not updated yet and knows only on and off.
var ErrNoLevels = errors.New("this server has no detailed diagnostics yet")

// Choose stores the person's answer in the account.
func (r *Recorder) Choose(ctx context.Context, t Transport, on bool) (Status, error) {
	if !r.sameServer(t) {
		return r.Cached(), errOtherServer
	}
	c, err := r.learn(t.DiagChoice(ctx, on, false))
	return r.status(c), err
}

// Decline says no to the administrator's request for the detailed level; the answer stays as it is.
func (r *Recorder) Decline(ctx context.Context, t Transport) (Status, error) {
	if !r.sameServer(t) {
		return r.Cached(), errOtherServer
	}
	c, err := r.learn(t.DiagDecline(ctx))
	return r.status(c), err
}

// SetLevel is Choose with the three levels. Choosing detailed again renews it.
func (r *Recorder) SetLevel(ctx context.Context, t Transport, level string) (Status, error) {
	if !r.sameServer(t) {
		return r.Cached(), errOtherServer
	}
	if level == LevelDetailed {
		// an older server would take it for a plain yes: ask it first
		st, err := t.DiagState(ctx)
		if err != nil {
			return r.Cached(), err
		}
		if !st.Levels {
			c, _ := r.learn(st, nil)
			return r.status(c), ErrNoLevels
		}
	}
	c, err := r.learn(t.DiagChoice(ctx, level != LevelOff, level == LevelDetailed))
	return r.status(c), err
}

// How long an answer of the server is good for while nothing is to be sent.
const (
	recheckOff  = 30 * time.Minute // the person may have said yes on the website
	recheckNone = 24 * time.Hour   // the server has no diagnostics
	recheckOn   = 10 * time.Minute // the account may have switched to the detailed level
	maxWait     = 6 * time.Hour
)

// due reports whether Flush has anything to do.
func (r *Recorder) due(c cache) bool {
	now := r.now().UnixMilli()
	// a time further ahead than the longest wait is from a clock that was wrong
	waiting := func(next int64) bool { return now < next && next-now <= maxWait.Milliseconds() }
	var remembered int64
	r.known(func(m *memory) { remembered = m.nextSend })
	if waiting(c.NextSend) || waiting(remembered) {
		return false
	}
	if c.active() && (r.Queued() > 0 || len(r.steps(c).Steps) > 0) {
		return true
	}
	every := recheckOff
	switch {
	case c.active() && !c.Levels:
		return false // an older server: nothing to learn until something is sent
	case c.active():
		every = recheckOn
	case !c.Available && c.Checked != 0:
		every = recheckNone
	}
	if i := interval(); i < 5*time.Minute { // tests
		every = min(every, 200*i)
	}
	age := now - c.Checked
	return age < 0 || age >= every.Milliseconds()
}

// schedule sets the time before which nothing more is done, after a success or one more failure. false: it could not be
// written down, and only this process knows.
func (r *Recorder) schedule(failed, done bool) bool {
	wait := interval()
	unlock, err := r.lock()
	if err != nil {
		r.known(func(m *memory) { m.nextSend = r.now().Add(wait).UnixMilli() })
		return false
	}
	defer unlock()
	c := r.cache()
	if failed {
		c.Fails = min(c.Fails+1, 10)
		wait = min(wait<<c.Fails, maxWait)
	} else if done {
		c.Fails = 0
	}
	c.NextSend = r.now().Add(wait).UnixMilli()
	r.known(func(m *memory) { m.nextSend = c.NextSend })
	return r.write("state.json", c) == nil
}

// Flush sends what waits, at most every few minutes, and learns a changed answer. It asks the server for the answer
// right before it sends, so nothing goes out after a no that was given elsewhere. Failures only make it wait longer.
func (r *Recorder) Flush(ctx context.Context, t Transport) {
	if r.server == "" || !r.due(r.cache()) || !r.sameServer(t) {
		return
	}
	// the next turn is written down before anything leaves: when that fails, nothing is sent
	written := r.schedule(false, false)
	c, err := r.learn(t.DiagState(ctx))
	if err == nil && written && c.active() {
		// errors first: the detailed steps never hold them up
		if err = r.send(ctx, t, c); err == nil {
			err = r.sendSteps(ctx, t, c)
		}
	}
	r.schedule(err != nil, true)
}

// wireID is one number for one event at one count: the same when the same is sent again.
func wireID(entry uint64, count uint32) uint64 {
	var b [12]byte
	binary.BigEndian.PutUint64(b[:], entry)
	binary.BigEndian.PutUint32(b[8:], count)
	h := sha256.Sum256(b[:])
	return binary.BigEndian.Uint64(h[:])>>16 + 1
}

func (r *Recorder) send(ctx context.Context, t Transport, c cache) error {
	var raw []json.RawMessage
	batch := map[uint64]uint32{} // entry -> its count, all of which is with the server afterwards
	for _, e := range r.queue(c).Events {
		var before uint32
		r.known(func(m *memory) { before = m.sent[e.Entry] })
		if e.Count <= before {
			continue // sent already; it could not be taken out of the file
		}
		w := e.Event
		w.Count, w.ID = e.Count-before, wireID(e.Entry, e.Count)
		b, err := json.Marshal(w)
		if err != nil {
			return err
		}
		raw = append(raw, b)
		batch[e.Entry] = e.Count
	}
	if len(raw) == 0 {
		return nil
	}
	if err := t.DiagSend(ctx, c.Answered, raw); err != nil {
		if api.IsStatus(err, 409) { // switched off or answered anew meanwhile
			_, err = r.learn(t.DiagState(ctx))
		}
		return err
	}
	r.known(func(m *memory) {
		for e, n := range batch {
			m.sent[e] = n
		}
	})
	unlock, err := r.lock()
	if err != nil {
		return nil // remembered above
	}
	defer unlock()
	sent := append(r.Sent(), raw...)
	if len(sent) > maxSent {
		sent = sent[len(sent)-maxSent:]
	}
	_ = r.write("sent.json", sent)
	// what happened again while this was on its way stays, with only the new repeats
	q := r.queue(r.cache())
	if q.Answered != c.Answered || q.Account != c.Account {
		return nil // answered anew meanwhile: learn has dealt with the file
	}
	var rest []entry
	r.known(func(m *memory) {
		for _, e := range q.Events {
			if n := m.sent[e.Entry]; n > 0 {
				if e.Count <= n {
					continue
				}
				e.Count -= n
				e.Entry = number()
			}
			rest = append(rest, e)
		}
	})
	q.Events = rest
	if r.write("queue.json", q) == nil {
		r.known(func(m *memory) { clear(m.sent) })
	}
	return nil
}

// sendSteps sends the waiting steps of the detailed level, in batches of the server's size.
func (r *Recorder) sendSteps(ctx context.Context, t Transport, c cache) error {
	for range maxSteps / stepBatch {
		q := r.steps(c)
		n := min(len(q.Steps), stepBatch)
		if n == 0 {
			return nil
		}
		raw := make([]json.RawMessage, n)
		for i, s := range q.Steps[:n] {
			b, err := json.Marshal(s)
			if err != nil {
				return err
			}
			raw[i] = b
		}
		err := t.DiagSteps(ctx, c.Answered, raw)
		switch {
		case api.IsStatus(err, 409): // switched off, answered anew or the 7 days ended
			now, lerr := r.learn(t.DiagState(ctx))
			if lerr == nil && !now.detailed(r.now()) {
				_ = os.Remove(r.path("steps.json"))
			}
			return lerr
		case api.IsStatus(err, 429), api.IsStatus(err, 404):
			// the day's limit is reached (or a server without steps): these are dropped, not sent again and again
		case err != nil:
			return err
		}
		unlock, lerr := r.lock()
		if lerr != nil {
			return nil // sent again later: the server keeps each once
		}
		gone := map[uint64]bool{}
		for _, s := range q.Steps[:n] {
			gone[s.ID] = true
		}
		now := r.steps(r.cache())
		now.Steps = slices.DeleteFunc(now.Steps, func(s Stage) bool { return gone[s.ID] })
		if err == nil {
			sent := append(r.Sent(), raw...)
			if len(sent) > maxSent {
				sent = sent[len(sent)-maxSent:]
			}
			_ = r.write("sent.json", sent)
		}
		werr := r.write("steps.json", now)
		unlock()
		if werr != nil {
			return werr
		}
	}
	return nil
}
