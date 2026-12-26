package diag

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"foxsync/internal/api"
)

// Transport is the server's side of the module (*api.Client).
type Transport interface {
	DiagState(ctx context.Context) (*api.DiagState, error)
	DiagChoice(ctx context.Context, on bool) (*api.DiagState, error)
	DiagSend(ctx context.Context, events []json.RawMessage) error
}

// Status is what the server and this computer know, for the app and the command line.
type Status struct {
	Available bool              `json:"available"` // the server has diagnostics
	ServerOn  bool              `json:"server_on"`
	Choice    string            `json:"choice"` // "on", "off" or "" (not answered)
	Queued    int               `json:"queued"`
	Sent      []json.RawMessage `json:"sent"`
}

func (r *Recorder) status(c cache) Status {
	s := Status{Available: c.Available, ServerOn: c.ServerOn, Choice: c.Choice, Queued: r.Queued(), Sent: r.Sent()}
	if s.Sent == nil {
		s.Sent = []json.RawMessage{}
	}
	return s
}

// Cached is the status without asking the server.
func (r *Recorder) Cached() Status { return r.status(r.cache()) }

// learn stores the server's answer. Without a yes nothing stays waiting.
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
	old := c.Account
	c.Checked = r.now().UnixMilli()
	c.Available = !gone
	if gone {
		c.ServerOn, c.Choice = false, ""
	} else {
		c.ServerOn, c.Choice, c.Account = st.ServerOn, "", st.Account
		if st.Choice == Yes || st.Choice == No {
			c.Choice = st.Choice
		}
	}
	if !c.active() || (old != "" && old != c.Account) {
		_ = os.Remove(r.path("queue.json"))
	}
	r.write("state.json", c)
	return c, nil
}

// Refresh asks the server. On a failure the cached status is returned with the error.
func (r *Recorder) Refresh(ctx context.Context, t Transport) (Status, error) {
	c, err := r.learn(t.DiagState(ctx))
	return r.status(c), err
}

// Choose stores the person's answer in the account.
func (r *Recorder) Choose(ctx context.Context, t Transport, on bool) (Status, error) {
	c, err := r.learn(t.DiagChoice(ctx, on))
	return r.status(c), err
}

// How long an answer of the server is good for while nothing is to be sent.
const (
	recheckOff  = 30 * time.Minute // the person may have said yes on the website
	recheckNone = 24 * time.Hour   // the server has no diagnostics
	maxWait     = 6 * time.Hour
)

// due reports whether Flush has anything to do.
func (r *Recorder) due(c cache) bool {
	now := r.now().UnixMilli()
	if now < c.NextSend {
		return false
	}
	if c.active() {
		return r.Queued() > 0
	}
	every := recheckOff
	if !c.Available && c.Checked != 0 {
		every = recheckNone
	}
	every = min(every, 200*interval()) // tests
	return now-c.Checked >= every.Milliseconds()
}

// Flush sends what waits, at most every few minutes, and learns a changed answer. It asks the server for the answer
// right before it sends, so nothing goes out after a no that was given elsewhere. Failures only make it wait longer.
func (r *Recorder) Flush(ctx context.Context, t Transport) {
	if r.server == "" || !r.due(r.cache()) {
		return
	}
	c, err := r.learn(t.DiagState(ctx))
	if err == nil && c.active() {
		err = r.send(ctx, t)
	}
	unlock, lerr := r.lock()
	if lerr != nil {
		return
	}
	defer unlock()
	c = r.cache()
	wait := interval()
	if err != nil {
		c.Fails = min(c.Fails+1, 10)
		wait = min(wait<<c.Fails, maxWait)
	} else {
		c.Fails = 0
	}
	c.NextSend = r.now().Add(wait).UnixMilli()
	r.write("state.json", c)
}

func (r *Recorder) send(ctx context.Context, t Transport) error {
	batch := readJSON[[]Event](r.path("queue.json"))
	if len(batch) == 0 {
		return nil
	}
	raw := make([]json.RawMessage, len(batch))
	for i, e := range batch {
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		raw[i] = b
	}
	if err := t.DiagSend(ctx, raw); err != nil {
		if api.IsStatus(err, 409) { // switched off meanwhile
			_, err = r.learn(t.DiagState(ctx))
		}
		return err
	}
	unlock, err := r.lock()
	if err != nil {
		return nil // sent; at worst it is counted twice
	}
	defer unlock()
	// what happened again while this was on its way stays, with only the new repeats
	var rest []Event
	for _, q := range readJSON[[]Event](r.path("queue.json")) {
		for _, b := range batch {
			if q.same(b) {
				q.Count -= min(q.Count, b.Count)
			}
		}
		if q.Count > 0 {
			rest = append(rest, q)
		}
	}
	r.write("queue.json", rest)
	sent := append(r.Sent(), raw...)
	if len(sent) > maxSent {
		sent = sent[len(sent)-maxSent:]
	}
	r.write("sent.json", sent)
	return nil
}
