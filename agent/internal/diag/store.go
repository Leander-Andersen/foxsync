package diag

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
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
	maxSteps = 200
)

// Answers of a person. Empty: not asked or not answered; nothing is collected then.
const (
	Yes = "on"
	No  = "off"
)

// cache is state.json. A yes is one particular yes of one account on one server: Server, Account and Answered name it,
// and what was collected under one is never sent under another.
type cache struct {
	Server    string `json:"server"`    // the address the rest was learned from
	Available bool   `json:"available"` // that server has the module
	ServerOn  bool   `json:"server_on"` // the administrator's switch
	Choice    string `json:"choice"`    // Yes, No or ""
	Account   string `json:"account"`   // an opaque tag of the account
	Answered  int64  `json:"answered"`  // the server's mark of the answer: another one is another answer
	Since     int64  `json:"since"`     // unix ms at which this computer learned of that answer
	Levels    bool   `json:"levels"`    // the server knows the detailed level
	// DetailUntil: the detailed level holds until then (unix ms). DetailAsked: an administrator asked for it.
	DetailUntil int64 `json:"detail_until,omitempty"`
	DetailAsked int64 `json:"detail_asked,omitempty"`
	Checked     int64 `json:"checked"` // unix ms of the last answer of the server
	NextSend    int64 `json:"next_send"`
	Fails       int   `json:"fails"`
	// the program files as they were at their last start, to notice one that changed without an update. Per file name:
	// foxsync.exe and foxsyncw.exe of one version differ.
	Programs map[string]program `json:"programs,omitempty"`
}

type program struct {
	Version string `json:"version"`
	Sum     string `json:"sum"`
}

// queueFile is queue.json: the waiting events, and the yes they were collected under.
type queueFile struct {
	Server   string  `json:"server"`
	Account  string  `json:"account"`
	Answered int64   `json:"answered"`
	Events   []entry `json:"events"`
}

// stepsFile is steps.json: the waiting steps of the detailed level, filed like the events.
type stepsFile struct {
	Server   string  `json:"server"`
	Account  string  `json:"account"`
	Answered int64   `json:"answered"`
	Steps    []Stage `json:"steps"`
}

type entry struct {
	Event
	Entry uint64 `json:"entry"` // random; stays while repeats are counted on the event
}

// What this process knows and could not necessarily write down (a full disk, a read-only folder).
var (
	memMu sync.Mutex
	mem   = map[string]*memory{} // by folder
)

type memory struct {
	nextSend int64
	sent     map[uint64]uint32 // entry -> how often of it has been sent but not taken out of queue.json
}

// known runs f on what is remembered of the folder.
func (r *Recorder) known(f func(*memory)) {
	memMu.Lock()
	defer memMu.Unlock()
	m := mem[r.dir]
	if m == nil {
		m = &memory{sent: map[uint64]uint32{}}
		mem[r.dir] = m
	}
	f(m)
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

const maxFile = 1 << 20 // none of the module's files comes near

func readJSON[T any](p string) (v T) {
	f, err := os.Open(p)
	if err != nil {
		return v
	}
	defer f.Close()
	if b, err := io.ReadAll(io.LimitReader(f, maxFile+1)); err == nil && len(b) <= maxFile {
		if json.Unmarshal(b, &v) != nil {
			var zero T
			return zero
		}
	}
	return v
}

// renameWait is how long a write waits for a file somebody else holds open (Windows): the lock is held meanwhile, and
// a report is worth less than a sync.
const renameWait = 100 * time.Millisecond

// failWrite lets a test make single files unwritable.
var failWrite func(name string) bool

// write replaces a file of the module. No waiting for the disk: what is damaged reads as empty, and empty sends nothing.
func (r *Recorder) write(n string, v any) error {
	if failWrite != nil && failWrite(n) {
		return errors.New("write failed")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(r.dir, ".tmp-"+n+"-*") // private (0600)
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = fsutil.RenameWithin(tmp.Name(), r.path(n), renameWait)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

func (r *Recorder) cache() cache {
	c := readJSON[cache](r.path("state.json"))
	if c.Server != r.server { // learned from another server: nothing is known
		return cache{Server: r.server}
	}
	return c
}

// active: there is a yes, and it is known which one.
func (c cache) active() bool {
	return c.Available && c.ServerOn && c.Choice == Yes && c.Account != "" && c.Answered > 0
}

// queue is what waits, when it was collected under the yes that holds now; anything else counts as nothing.
func (r *Recorder) queue(c cache) queueFile {
	q := readJSON[queueFile](r.path("queue.json"))
	if !c.active() || q.Server != r.server || q.Account != c.Account || q.Answered != c.Answered {
		return queueFile{Server: r.server, Account: c.Account, Answered: c.Answered}
	}
	return q
}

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

// number is a random number from 1 to 2^48: it says nothing about anybody.
func number() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint64(b[:])>>16 + 1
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
	c := r.cache() // again: a no may have arrived meanwhile
	if !c.active() {
		return
	}
	q := r.queue(c)
	n := entry{Event: e, Entry: number()}
	if i := slices.IndexFunc(q.Events, func(o entry) bool { return e.same(o.Event) }); i >= 0 {
		n.Entry = q.Events[i].Entry
		n.Count += q.Events[i].Count
		n.DurationMS = max(n.DurationMS, q.Events[i].DurationMS)
		q.Events = slices.Delete(q.Events, i, i+1)
	}
	q.Events = append(q.Events, n)
	if len(q.Events) > maxQueue {
		q.Events = q.Events[len(q.Events)-maxQueue:]
	}
	_ = r.write("queue.json", q)
}

// Sent is what left this computer, newest last, exactly as it was sent.
func (r *Recorder) Sent() []json.RawMessage { return readJSON[[]json.RawMessage](r.path("sent.json")) }

// Queued is the number of events waiting to be sent.
func (r *Recorder) Queued() int { return len(r.queue(r.cache()).Events) }

func (c cache) detailed(now time.Time) bool { return c.active() && now.UnixMilli() < c.DetailUntil }

// Detailed reports whether every step is recorded: a yes, and the account chose the detailed level and it still holds.
func (r *Recorder) Detailed() bool { return r.cache().detailed(r.now()) }

// steps is what waits of the detailed level, under the yes that holds now.
func (r *Recorder) steps(c cache) stepsFile {
	q := readJSON[stepsFile](r.path("steps.json"))
	if !c.active() || q.Server != r.server || q.Account != c.Account || q.Answered != c.Answered {
		return stepsFile{Server: r.server, Account: c.Account, Answered: c.Answered}
	}
	return q
}

// Stage queues one step of the detailed level. It does nothing unless Detailed; failures are ignored. Its own queue
// and limit: it never takes the place of an event.
func (r *Recorder) Stage(s Stage) {
	if !r.Detailed() {
		return
	}
	s.Time, s.Version, s.OSVersion = r.now().Unix(), ParseVersion(state.RunningVersion), osVersion()
	s.OS = OS(index(osNames, runtime.GOOS))
	s.Arch = Arch(index(archNames, runtime.GOARCH))
	s.ID = number()
	s.rounded()
	unlock, err := r.lock()
	if err != nil {
		return
	}
	defer unlock()
	c := r.cache() // again: a no may have arrived meanwhile
	if !c.detailed(r.now()) {
		return
	}
	q := r.steps(c)
	q.Steps = append(q.Steps, s)
	if len(q.Steps) > maxSteps {
		q.Steps = q.Steps[len(q.Steps)-maxSteps:]
	}
	_ = r.write("steps.json", q)
}

func interval() time.Duration { return testknob.Millis("FOXSYNC_TEST_DIAG_MS", 5*time.Minute) }
