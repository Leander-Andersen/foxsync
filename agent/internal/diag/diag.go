// TEMPORARY developer diagnostics — remove before the repo goes public.
//
// Package diag collects a few diagnostic events (errors, warnings, timings, a resource snapshot) in a
// small bounded in-memory queue and sends them in batches to the Worker's POST /api/diag, where they
// land in the D1 table diag_events for the developer to query. It exists only to find out why a sync
// is slow or heavy on real machines; docs/DEPLOY.md ("Removing the diagnostics channel") lists
// everything to delete.
//
// Rules of the package:
//   - never blocks or fails a sync: every call is best-effort, a send error is swallowed;
//   - privacy: only profile-relative file names, sizes, counts, durations, versions and scrubbed error
//     messages are ever recorded (see scrub.go). No contents, pref values, URLs, emails, keys or
//     absolute paths.
//   - the server answers 404 when it has the channel switched off (DIAG_ENABLED); the first 404 turns
//     sending off for the rest of the process.
package diag

import (
	"context"
	"encoding/json"
	"runtime"
	"sync"
	"time"
)

const (
	// QueueMax is the queue capacity; when full the oldest event is dropped.
	QueueMax = 200
	// BatchMax is the most events in one POST (the server accepts 50).
	BatchMax = 50
	// batchBytes keeps a batch well below the server's 64 KB body cap.
	batchBytes = 48 << 10
	// maxBatchesPerFlush bounds the work of one Flush call.
	maxBatchesPerFlush = 2
)

// Event kinds understood by the server.
const (
	KindError    = "error"
	KindWarn     = "warn"
	KindTiming   = "timing"
	KindResource = "resource"
	KindInfo     = "info"
)

// Event is one queued diagnostic event (also the wire format).
type Event struct {
	T          int64          `json:"t"` // unix ms on this machine
	Kind       string         `json:"kind"`
	Event      string         `json:"event"`
	File       string         `json:"file,omitempty"` // profile-relative
	DurationMS *int64         `json:"duration_ms,omitempty"`
	Data       map[string]any `json:"data,omitempty"`
}

// Sender posts one JSON body to /api/diag and returns the HTTP status.
type Sender func(ctx context.Context, body []byte) (status int, err error)

type recorder struct {
	mu       sync.Mutex
	queue    []Event
	dropped  int
	off      bool // the server answered 404, or sending is switched off
	sender   Sender
	version  string
	flushing sync.Mutex // one flush at a time
}

var def = &recorder{}

// Init sets the agent version and the home directories scrubbed to "~" in error messages.
func Init(version string, homes ...string) {
	def.mu.Lock()
	def.version = version
	def.mu.Unlock()
	AddHomes(homes...)
}

// SetSender installs the transport (set by engine.Open once the device is enrolled).
func SetSender(s Sender) {
	def.mu.Lock()
	def.sender = s
	def.mu.Unlock()
}

// Disable turns recording and sending off for the rest of the process.
func Disable() {
	def.mu.Lock()
	def.off, def.queue = true, nil
	def.mu.Unlock()
}

func (r *recorder) add(e Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.off {
		return
	}
	if len(r.queue) >= QueueMax {
		r.queue = append(r.queue[:0], r.queue[1:]...)
		r.dropped++
	}
	r.queue = append(r.queue, e)
}

// Record queues an event. file is profile-relative (anything absolute is dropped); data holds numbers,
// bools and short strings only (strings are scrubbed).
func Record(kind, event, file string, d time.Duration, data map[string]any) {
	e := Event{T: time.Now().UnixMilli(), Kind: kind, Event: event, File: RelFile(file), Data: cleanData(data)}
	if d > 0 {
		ms := d.Milliseconds()
		e.DurationMS = &ms
	}
	def.add(e)
}

func Info(event string, data map[string]any)       { Record(KindInfo, event, "", 0, data) }
func Warn(event, file string, data map[string]any) { Record(KindWarn, event, file, 0, data) }
func Timing(event string, d time.Duration, data map[string]any) {
	if d <= 0 {
		d = time.Millisecond
	}
	Record(KindTiming, event, "", d, data)
}

// Error records an error event; the message is scrubbed.
func Error(event string, err error, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	if err != nil {
		data["msg"] = err.Error()
	}
	Record(KindError, event, "", 0, data)
}

// Resource records a snapshot of this process (RSS, CPU time, goroutines, Go heap).
func Resource() {
	def.mu.Lock()
	dropped := def.dropped
	def.mu.Unlock()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	data := map[string]any{
		"rss_kb":     rssKB(),
		"cpu_ms":     cpuMS(),
		"goroutines": runtime.NumGoroutine(),
		"heap_kb":    int64(ms.HeapAlloc >> 10),
		"queue_drop": dropped,
	}
	Record(KindResource, "process", "", 0, data)
}

// Flush sends queued events (at most maxBatchesPerFlush batches). It never returns an error and never
// blocks longer than ctx allows. Events that could not be sent are kept (bounded) for the next flush;
// a 404 turns sending off for good.
func Flush(ctx context.Context) {
	def.flushing.Lock()
	defer def.flushing.Unlock()
	for i := 0; i < maxBatchesPerFlush && ctx.Err() == nil; i++ {
		def.mu.Lock()
		send, version, off := def.sender, def.version, def.off
		n := min(len(def.queue), BatchMax)
		batch := append([]Event(nil), def.queue[:n]...)
		def.mu.Unlock()
		if off || send == nil || n == 0 {
			return
		}
		body, used := encode(version, batch)
		if used == 0 {
			// a single event that cannot be encoded: drop it
			def.mu.Lock()
			def.queue = def.queue[1:]
			def.mu.Unlock()
			continue
		}
		status, err := send(ctx, body)
		switch {
		case err == nil && status >= 200 && status < 300:
			def.mu.Lock()
			def.queue = def.queue[used:]
			def.mu.Unlock()
		case err == nil && status == 404:
			Disable()
			return
		case err == nil && status >= 400 && status < 500 && status != 429 && status != 401 && status != 403:
			// the server will never accept these (bad shape): drop the batch, keep going
			def.mu.Lock()
			def.queue = def.queue[used:]
			def.mu.Unlock()
			return
		default:
			return // network error, 401/403/429/5xx: keep the events, try again at the next flush
		}
	}
}

// encode marshals as many leading events of batch as fit the byte budget.
func encode(version string, batch []Event) ([]byte, int) {
	for n := len(batch); n > 0; n = n * 3 / 4 {
		b, err := json.Marshal(struct {
			AgentVersion string  `json:"agent_version"`
			OS           string  `json:"os"`
			Arch         string  `json:"arch"`
			Events       []Event `json:"events"`
		}{version, runtime.GOOS, runtime.GOARCH, batch[:n]})
		if err == nil && len(b) <= batchBytes {
			return b, n
		}
		if n == 1 {
			break
		}
	}
	return nil, 0
}

// Pending is the number of queued events (tests).
func Pending() int {
	def.mu.Lock()
	defer def.mu.Unlock()
	return len(def.queue)
}

// Reset clears all state (tests).
func Reset() {
	def.mu.Lock()
	def.queue, def.dropped, def.off, def.sender, def.version = nil, 0, false, nil, ""
	def.mu.Unlock()
	homesMu.Lock()
	homes = nil
	homesMu.Unlock()
}
