package diag

import (
	"context"
	"sync"
	"time"

	"foxsync/internal/api"
)

// The detailed level (DESIGN section 101): every step of a sync and of an update, also when it went well, with what it
// found, left out, uploaded and wrote, and where the time went. The same rule as for Event: numbers and values of closed
// lists only (TestEventHoldsNoText).

type (
	DetailStep uint8
	Result     uint8
	Family     uint8
	Layer      uint8
)

const (
	DetailScan DetailStep = iota
	DetailUpload
	DetailDownload
	DetailApply
	DetailPush
	DetailPull
	DetailFirstTransfer
	DetailUpdateCheck
	DetailUpdateDownload
	DetailUpdatePlace
	DetailUpdateRestart
)

const (
	ResultOK Result = iota
	ResultNothing
	ResultFailed
)

const (
	FamilyNone Family = iota
	FamilyFirefox
	FamilyChromium
)

const (
	LayerNone Layer = iota
	LayerCommon
	LayerNative
)

var (
	detailStepNames = []string{"scan", "upload", "download", "apply", "push", "pull", "first_transfer", "update_check", "update_download", "update_place", "update_restart"}
	resultNames     = []string{"ok", "nothing", "failed"}
	familyNames     = []string{"none", "firefox", "chromium"}
	layerNames      = []string{"none", "common", "native", "mapped"}
)

func (v DetailStep) MarshalText() ([]byte, error) { return name(detailStepNames, uint8(v)), nil }
func (v Result) MarshalText() ([]byte, error)     { return name(resultNames, uint8(v)), nil }
func (v Family) MarshalText() ([]byte, error)     { return name(familyNames, uint8(v)), nil }
func (v Layer) MarshalText() ([]byte, error)      { return name(layerNames, uint8(v)), nil }
func (v *DetailStep) UnmarshalText(b []byte) error {
	*v = DetailStep(index(detailStepNames, string(b)))
	return nil
}
func (v *Result) UnmarshalText(b []byte) error {
	*v = Result(index(resultNames, string(b)))
	return nil
}
func (v *Family) UnmarshalText(b []byte) error {
	*v = Family(index(familyNames, string(b)))
	return nil
}
func (v *Layer) UnmarshalText(b []byte) error { *v = Layer(index(layerNames, string(b))); return nil }

// ParseLayer is a layer's name ("common", "native"; anything else: none).
func ParseLayer(s string) Layer { return Layer(index(layerNames, s)) }

// Counts is how many of each kind.
type Counts struct {
	Bookmarks  uint64 `json:"bookmarks,omitempty"`
	History    uint64 `json:"history,omitempty"`
	Settings   uint64 `json:"settings,omitempty"`
	Extensions uint64 `json:"extensions,omitempty"`
	Files      uint64 `json:"files,omitempty"`
}

// Why is how many were left out, by reason.
type Why struct {
	InUse      uint64 `json:"in_use,omitempty"`
	Unreadable uint64 `json:"unreadable,omitempty"`
	Excluded   uint64 `json:"excluded,omitempty"` // by the rules of what syncs
	TooLarge   uint64 `json:"too_large,omitempty"`
}

// Stage is one step of the detailed level.
type Stage struct {
	Time      int64      `json:"time"`
	Version   Version    `json:"version"`
	OS        OS         `json:"os"`
	OSVersion OSVersion  `json:"os_version"`
	Arch      Arch       `json:"arch"`
	Browser   Browser    `json:"browser"`
	Family    Family     `json:"family"`
	Layer     Layer      `json:"layer"`
	Step      DetailStep `json:"step"`
	Result    Result     `json:"result"`
	Code      Code       `json:"code"`
	// Run is a random number shared by the steps of one sync, Seq their order.
	Run      uint64 `json:"run,omitempty"`
	Seq      uint32 `json:"seq"`
	Found    Counts `json:"found"`
	LeftOut  Counts `json:"left_out"`
	Uploaded Counts `json:"uploaded"`
	Written  Counts `json:"written"`
	Why      Why    `json:"why"`
	// How long the step took and how much it moved; then where the time went since the step before.
	DurationMS uint64 `json:"duration_ms,omitempty"`
	Bytes      uint64 `json:"bytes,omitempty"`
	Requests   uint64 `json:"requests,omitempty"`
	Parallel   uint64 `json:"parallel,omitempty"`
	ReadMS     uint64 `json:"read_ms,omitempty"`    // reading the profile and packing it
	EncryptMS  uint64 `json:"encrypt_ms,omitempty"` // added up over what ran side by side
	ServerMS   uint64 `json:"server_ms,omitempty"`  // waiting for the server's answers
	TransferMS uint64 `json:"transfer_ms,omitempty"`
	ApplyMS    uint64 `json:"apply_ms,omitempty"` // writing into the browser
	ID         uint64 `json:"id,omitempty"`
}

// stepBatch is what the server takes in one request.
const stepBatch = 50

// rounded keeps two leading digits of every count, size and time.
func (s *Stage) rounded() {
	for _, c := range []*Counts{&s.Found, &s.LeftOut, &s.Uploaded, &s.Written} {
		c.Bookmarks, c.History, c.Settings, c.Extensions, c.Files = round(c.Bookmarks), round(c.History), round(c.Settings), round(c.Extensions), round(c.Files)
	}
	for _, n := range []*uint64{&s.Why.InUse, &s.Why.Unreadable, &s.Why.Excluded, &s.Why.TooLarge, &s.DurationMS, &s.Bytes, &s.Requests, &s.Parallel,
		&s.ReadMS, &s.EncryptMS, &s.ServerMS, &s.TransferMS, &s.ApplyMS} {
		*n = round(*n)
	}
}

// Millis is a duration as a Stage holds it.
func Millis(d time.Duration) uint64 { return uint64(max(d.Milliseconds(), 0)) }

// Run collects the steps of one sync. A nil Run (the level is not detailed) does nothing.
type Run struct {
	// Meter is counted into by the requests made with the context Begin returned.
	Meter api.Meter

	rec     *Recorder
	browser Browser
	family  Family
	id      uint64

	mu    sync.Mutex
	seq   uint32
	total Stage // what the steps so far added up to
}

type runKey struct{}

// RunOf is the run ctx belongs to, or nil.
func RunOf(ctx context.Context) *Run {
	r, _ := ctx.Value(runKey{}).(*Run)
	return r
}

// Begin starts a run unless ctx has one or the level is not detailed.
func (r *Recorder) Begin(ctx context.Context, browser Browser, family Family) context.Context {
	if RunOf(ctx) != nil || !r.Detailed() {
		return ctx
	}
	run := &Run{rec: r, browser: browser, family: family, id: number()}
	return api.WithMeter(context.WithValue(ctx, runKey{}, run), &run.Meter)
}

// Steps is the number of steps recorded so far.
func (run *Run) Steps() int {
	if run == nil {
		return 0
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	return int(run.seq)
}

// Step records a step, with what the meter counted since the step before.
func (run *Run) Step(s Stage) {
	if run == nil {
		return
	}
	m := &run.Meter
	s.Requests = uint64(m.Requests.Swap(0))
	s.Bytes = uint64(m.Bytes.Swap(0))
	s.Parallel = uint64(m.Parallel.Swap(0))
	s.EncryptMS = Millis(time.Duration(m.Encrypt.Swap(0)))
	s.ServerMS = Millis(time.Duration(m.Server.Swap(0)))
	s.TransferMS = Millis(time.Duration(m.Transfer.Swap(0)))
	run.mu.Lock()
	t := &run.total
	t.Requests += s.Requests
	t.Bytes += s.Bytes
	t.Parallel = max(t.Parallel, s.Parallel)
	t.EncryptMS += s.EncryptMS
	t.ServerMS += s.ServerMS
	t.TransferMS += s.TransferMS
	t.ReadMS += s.ReadMS
	t.ApplyMS += s.ApplyMS
	run.seq++
	s.Run, s.Seq, s.Browser, s.Family = run.id, run.seq, run.browser, run.family
	run.mu.Unlock()
	run.rec.Stage(s)
}

// Summary records the end of a push, pull or first transfer, with the run's totals.
func (run *Run) Summary(s Stage) {
	if run == nil {
		return
	}
	m := &run.Meter
	run.mu.Lock()
	t := run.total
	s.Requests, s.Bytes, s.Parallel = t.Requests+uint64(m.Requests.Load()), t.Bytes+uint64(m.Bytes.Load()), max(t.Parallel, uint64(m.Parallel.Load()))
	s.ReadMS, s.ApplyMS = t.ReadMS, t.ApplyMS
	s.EncryptMS = t.EncryptMS + Millis(time.Duration(m.Encrypt.Load()))
	s.ServerMS = t.ServerMS + Millis(time.Duration(m.Server.Load()))
	s.TransferMS = t.TransferMS + Millis(time.Duration(m.Transfer.Load()))
	run.seq++
	s.Run, s.Seq, s.Browser, s.Family = run.id, run.seq, run.browser, run.family
	run.mu.Unlock()
	run.rec.Stage(s)
}
