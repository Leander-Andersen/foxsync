package diag

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/platform"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
)

// Everything of the module is in <data>/diag: what the server last said (state.json), what waits to be sent
// (queue.json), what was sent, exactly as it was sent (sent.json), and the crash output of the background sync.
const (
	maxQueue = 50
	maxSent  = 50
)

// Answers of a person. Empty: not asked or not answered; nothing is collected then.
const (
	Yes = "on"
	No  = "off"
)

type cache struct {
	Server    string `json:"server"`    // the address the rest was learned from
	Available bool   `json:"available"` // that server has the module
	ServerOn  bool   `json:"server_on"` // the administrator's switch
	Choice    string `json:"choice"`    // Yes, No or ""
	Account   string `json:"account"`   // an opaque tag: a queue never goes to another account than it was made for
	Checked   int64  `json:"checked"`   // unix ms of the last answer of the server
	NextSend  int64  `json:"next_send"`
	Fails     int    `json:"fails"`
	// the program file as it was at the last start, to notice one that changed without an update
	ProgramVersion string `json:"program_version,omitempty"`
	ProgramSum     string `json:"program_sum,omitempty"`
}

// Recorder records and sends for one data folder.
type Recorder struct {
	dir    string
	server string // the configured server
	now    func() time.Time
}

// For is the recorder of this computer's state.
func For(st *state.State) *Recorder {
	r := &Recorder{dir: filepath.Join(st.Env.DataDir, "diag"), now: time.Now}
	if cfg, err := st.LoadConfig(); err == nil {
		r.server = cfg.Server
	}
	return r
}

func (r *Recorder) path(n string) string { return filepath.Join(r.dir, n) }

// lock serialises the programs of this computer (background sync, app, command line). It is never held while the
// network is used.
func (r *Recorder) lock() (func(), error) {
	if err := fsutil.MkdirPrivate(r.dir); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(r.path("lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// a sync must never wait here: a lock held by someone else means this report is dropped after a moment
	for i := 0; ; i++ {
		if err = platform.LockFile(f, false); err == nil {
			return func() { platform.UnlockFile(f); f.Close() }, nil
		}
		if i == 20 {
			f.Close()
			return nil, err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func readJSON[T any](p string) (v T) {
	if b, err := os.ReadFile(p); err == nil && len(b) < 1<<20 {
		if json.Unmarshal(b, &v) != nil {
			var zero T
			return zero
		}
	}
	return v
}

func (r *Recorder) write(n string, v any) {
	if b, err := json.Marshal(v); err == nil {
		_ = fsutil.WriteFileAtomic(r.path(n), b, 0o600)
	}
}

func (r *Recorder) cache() cache {
	c := readJSON[cache](r.path("state.json"))
	if c.Server != r.server { // learned from another server: nothing is known
		return cache{Server: r.server, ProgramVersion: c.ProgramVersion, ProgramSum: c.ProgramSum}
	}
	return c
}

func (c cache) active() bool { return c.Available && c.ServerOn && c.Choice == Yes }

// Active reports whether events are collected: the server has the module, its switch is on and the account said yes.
func (r *Recorder) Active() bool { return r.cache().active() }

// Obs is one thing that happened. Like Event it has room for numbers and listed values only.
type Obs struct {
	Step     Step
	Code     Code
	Browser  Browser
	Kind     Kind
	Count    int // repeats or things; below 1 is 1
	Duration time.Duration
	Files    int
	Bytes    int64
}

func (r *Recorder) event(o Obs) Event {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	e := Event{
		Time: r.now().Unix(), Version: ParseVersion(state.RunningVersion), OSVersion: osVersion(),
		Step: o.Step, Code: o.Code, Browser: o.Browser, Kind: o.Kind, Count: uint32(max(o.Count, 1)),
		DurationMS: round(uint64(max(o.Duration.Milliseconds(), 0))),
		Files:      round(uint64(max(o.Files, 0))), Bytes: round(uint64(max(o.Bytes, 0))),
		MemoryMB: uint32(round(m.Sys >> 20)),
	}
	e.OS = OS(index(osNames, runtime.GOOS))
	e.Arch = Arch(index(archNames, runtime.GOARCH))
	return e
}

func (e Event) same(o Event) bool {
	return e.Step == o.Step && e.Code == o.Code && e.Browser == o.Browser && e.Kind == o.Kind && e.Version == o.Version
}

// Record queues what happened, or counts it onto the same thing already waiting. It does nothing unless Active.
// Failures are ignored: diagnostics never harm what they describe.
func (r *Recorder) Record(o Obs) {
	if !r.cache().active() {
		return
	}
	e := r.event(o)
	unlock, err := r.lock()
	if err != nil {
		return
	}
	defer unlock()
	q := readJSON[[]Event](r.path("queue.json"))
	if i := slices.IndexFunc(q, e.same); i >= 0 {
		e.Count += q[i].Count
		e.DurationMS = max(e.DurationMS, q[i].DurationMS)
		q = slices.Delete(q, i, i+1)
	}
	q = append(q, e)
	if len(q) > maxQueue {
		q = q[len(q)-maxQueue:]
	}
	r.write("queue.json", q)
}

// Sent is what left this computer, newest last, exactly as it was sent.
func (r *Recorder) Sent() []json.RawMessage { return readJSON[[]json.RawMessage](r.path("sent.json")) }

// Queued is the number of events waiting to be sent.
func (r *Recorder) Queued() int { return len(readJSON[[]Event](r.path("queue.json"))) }

func interval() time.Duration { return testknob.Millis("FOXSYNC_TEST_DIAG_MS", 5*time.Minute) }
