package diag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"foxsync/internal/api"
)

// The privacy rule of the module is the type: nothing in an Event or an Obs can hold text.
func TestEventHoldsNoText(t *testing.T) {
	var walk func(t reflect.Type, at string)
	walk = func(ty reflect.Type, at string) {
		switch ty.Kind() {
		case reflect.Struct:
			for i := range ty.NumField() {
				walk(ty.Field(i).Type, at+"."+ty.Field(i).Name)
			}
		case reflect.Bool, reflect.Int, reflect.Int64, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		default:
			t.Errorf("%s is a %s: only numbers and listed values may be in a report", at, ty.Kind())
		}
	}
	walk(reflect.TypeFor[Event](), "Event")
	walk(reflect.TypeFor[Obs](), "Obs")
	walk(reflect.TypeFor[Stage](), "Stage")
	// every field of a step on the wire is a number, a word of a closed list, or an object of numbers
	words := map[string][]string{"version": nil, "os_version": nil, "os": osNames, "arch": archNames, "browser": browserNames,
		"family": familyNames, "layer": layerNames, "step": detailStepNames, "result": resultNames, "code": codeNames}
	out, _ := json.Marshal(Stage{Step: 200, Result: 200, Family: 200, Layer: 200, Code: 200, Found: Counts{1, 2, 3, 4, 5}, Why: Why{1, 2, 3, 4}})
	var sent map[string]any
	if err := json.Unmarshal(out, &sent); err != nil {
		t.Fatal(err)
	}
	for k, v := range sent {
		switch x := v.(type) {
		case float64:
		case map[string]any:
			for _, n := range x {
				if _, ok := n.(float64); !ok {
					t.Errorf("%s holds %v", k, n)
				}
			}
		case string:
			list, ok := words[k]
			if !ok || list != nil && !slices.Contains(list, x) {
				t.Errorf("%s = %q is not of a closed list", k, x)
			}
		default:
			t.Errorf("%s is %T", k, v)
		}
	}
	// a value outside the list is written as the list's "other", never as itself
	b, _ := json.Marshal(Event{Step: 200, Code: 200, Browser: 200, Kind: 200, OS: 200, Arch: 200})
	for _, want := range []string{`"step":"start"`, `"code":"other"`, `"browser":"none"`, `"os":"other"`, `"arch":"other"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s missing in %s", want, b)
		}
	}
}

func TestVersionsAndRounding(t *testing.T) {
	for in, want := range map[string]string{"0.12.0": "0.12.0", "0.12.0-b.7": "0.12.0-b.7", "0.2.0-dev": "0.2.0-dev", "/home/alice": "0.0.0"} {
		if b, _ := ParseVersion(in).MarshalText(); string(b) != want {
			t.Errorf("version %q: %s", in, b)
		}
	}
	for in, want := range map[string]string{"7.0.14-26-pve": "7.0.14", "6.8-foo": "6.8.0", "host.example.org": "0.0.0"} {
		if b, _ := ParseOSVersion(in).MarshalText(); string(b) != want {
			t.Errorf("system %q: %s", in, b)
		}
	}
	for in, want := range map[uint64]uint64{0: 0, 7: 7, 99: 99, 104: 100, 123456789: 120000000} {
		if got := round(in); got != want {
			t.Errorf("round(%d) = %d", in, got)
		}
	}
}

func TestClassify(t *testing.T) {
	for want, err := range map[Code]error{
		CodeDiskFull:        fmt.Errorf("write /home/alice/x: %w", syscall.ENOSPC),
		CodeNoPermission:    &fs.PathError{Op: "open", Path: "/home/alice", Err: fs.ErrPermission},
		CodeOffline:         &url.Error{Op: "Get", URL: "https://example.org", Err: errors.New("connection refused")},
		CodeServerError:     fmt.Errorf("layer common: %w", &api.APIError{Status: 503, Code: "x"}),
		CodeLoginRefused:    &api.APIError{Status: 401, Code: "unauthorized"},
		CodeTooOld:          &api.APIError{Status: 426, Code: "agent_too_old"},
		CodeDBLocked:        errors.New("sqlite: database is locked (5) (SQLITE_BUSY)"),
		CodeFileMissing:     &fs.PathError{Op: "open", Path: "x", Err: fs.ErrNotExist},
		CodeOther:           errors.New("something about /home/alice"),
		CodeQuota:           &api.APIError{Status: 429, Code: "quota_exceeded"},
		CodeAccountDisabled: &api.APIError{Status: 403, Code: "account_disabled"},
	} {
		if got := Classify(err); got != want {
			t.Errorf("Classify(%v) = %d, want %d", err, got, want)
		}
	}
}

// fake is a server: its answer, and every byte it received.
type fake struct {
	state    api.DiagState
	gone     bool
	down     bool
	asked    int
	received []string
	during   func()
	steps    []json.RawMessage
	stepsErr error
}

// answer is what the server says: a tag of the account and a mark of the answer always come with a choice.
func (f *fake) answer() *api.DiagState {
	s := f.state
	if s.Account == "" {
		s.Account = "a"
	}
	if s.Choice != "" && s.Answered == 0 {
		s.Answered = 1
	}
	return &s
}

// say is an answer given elsewhere (the website): a new mark when it differs.
func (f *fake) say(choice string) {
	if f.state.Choice != choice {
		f.state.Choice, f.state.Answered = choice, f.answer().Answered+1
	}
}

func (f *fake) DiagState(context.Context) (*api.DiagState, error) {
	f.asked++
	if f.down {
		return nil, errors.New("unreachable")
	}
	if f.gone {
		return nil, &api.APIError{Status: 404, Code: "not_found"}
	}
	return f.answer(), nil
}
func (f *fake) DiagChoice(ctx context.Context, on bool, _ bool) (*api.DiagState, error) {
	f.say(map[bool]string{true: Yes, false: No}[on])
	return f.DiagState(ctx)
}
func (f *fake) DiagDecline(ctx context.Context) (*api.DiagState, error) { return f.DiagState(ctx) }
func (f *fake) DiagSteps(_ context.Context, _ int64, steps []json.RawMessage) error {
	if f.stepsErr != nil {
		return f.stepsErr
	}
	f.steps = append(f.steps, steps...)
	return nil
}
func (f *fake) DiagSend(_ context.Context, answered int64, events []json.RawMessage) error {
	if f.down {
		return errors.New("unreachable")
	}
	if a := f.answer(); a.Choice != Yes || a.Answered != answered {
		return &api.APIError{Status: 409, Code: "diag_off"}
	}
	for _, e := range events {
		f.received = append(f.received, string(e))
	}
	if f.during != nil {
		f.during()
	}
	return nil
}

func rec(t *testing.T) (*Recorder, *time.Time) {
	now := time.Unix(1_800_000_000, 0)
	r := &Recorder{dir: t.TempDir() + "/diag", server: "https://example.org", now: func() time.Time { return now }}
	return r, &now
}

var obs = Obs{Step: StepPush, Code: CodeDiskFull, Browser: BrowserFirefox}

func TestNothingBeforeAYesAfterANoOrWithTheServerSwitchOff(t *testing.T) {
	ctx := context.Background()
	for name, st := range map[string]api.DiagState{
		"not answered": {ServerOn: true}, "no": {ServerOn: true, Choice: No}, "server off": {Choice: Yes},
	} {
		r, now := rec(t)
		f := &fake{state: st}
		r.Record(obs) // before anything is known
		r.Flush(ctx, f)
		r.Record(obs)
		*now = now.Add(48 * time.Hour)
		r.Flush(ctx, f)
		if r.Queued() != 0 || len(f.received) != 0 {
			t.Errorf("%s: queued %d, sent %v", name, r.Queued(), f.received)
		}
	}
}

func TestSendRepeatsSwitchOffAndOldServer(t *testing.T) {
	ctx := context.Background()
	r, now := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true, Account: "a"}}
	if _, err := r.Choose(ctx, f, true); err != nil {
		t.Fatal(err)
	}
	for range 14 {
		r.Record(obs)
	}
	if r.Queued() != 1 {
		t.Fatalf("repeats are counted on one event, got %d", r.Queued())
	}
	// server unreachable: kept, and tried again later with growing pauses
	f.down = true
	r.Flush(ctx, f)
	asked := f.asked
	r.Flush(ctx, f)
	if f.asked != asked {
		t.Error("asked again at once after a failure")
	}
	f.down = false
	*now = now.Add(maxWait)
	f.during = func() { r.Record(obs) } // happens again while the batch is on its way
	r.Flush(ctx, f)
	f.during = nil
	if len(f.received) != 1 || !strings.Contains(f.received[0], `"count":14`) || !strings.Contains(f.received[0], `"code":"disk_full"`) {
		t.Fatalf("received %v", f.received)
	}
	if sent := r.Sent(); len(sent) != 1 || string(sent[0]) != f.received[0] {
		t.Errorf("the record of what was sent differs: %s", sent)
	}
	if q := r.queue(r.cache()).Events; len(q) != 1 || q[0].Count != 1 {
		t.Errorf("the repeat during the send stays: %+v", q)
	}
	// the next one waits a few minutes
	r.Flush(ctx, f)
	if len(f.received) != 1 {
		t.Error("sent twice within the interval")
	}
	// switched off elsewhere (the website): nothing more goes out, and what waited is dropped
	f.say(No)
	*now = now.Add(time.Hour)
	r.Flush(ctx, f)
	if len(f.received) != 1 || r.Queued() != 0 || r.Active() {
		t.Errorf("after a no: %v, queued %d", f.received, r.Queued())
	}
	// another account on the same computer does not get what was queued for the first
	r.Choose(ctx, f, true)
	r.Record(obs)
	f.state.Account = "b"
	r.Refresh(ctx, f)
	if r.Queued() != 0 {
		t.Error("the queue went to another account")
	}
	// a server without the module
	f.gone = true
	s, err := r.Refresh(ctx, f)
	if err != nil || s.Available || r.Active() {
		t.Errorf("old server: %+v, %v", s, err)
	}
}

func TestQueueIsBounded(t *testing.T) {
	r, _ := rec(t)
	r.Choose(context.Background(), &fake{state: api.DiagState{ServerOn: true}}, true)
	for s := range 20 {
		for c := range 20 {
			r.Record(Obs{Step: Step(s % len(stepNames)), Code: Code(c)})
		}
	}
	if r.Queued() != maxQueue {
		t.Errorf("queued %d", r.Queued())
	}
}

func TestProgramChangedWithoutAnUpdate(t *testing.T) {
	r, _ := rec(t)
	r.Choose(context.Background(), &fake{state: api.DiagState{ServerOn: true}}, true)
	exe := t.TempDir() + "/foxsync"
	write := func(s string) {
		if err := os.WriteFile(exe, []byte(s), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write("one")
	r.checkProgram(exe, "0.12.0")
	r.checkProgram(exe, "0.12.0")
	write("two") // another version: an update, nothing to report
	r.checkProgram(exe, "0.12.1")
	if r.Queued() != 0 {
		t.Fatal("reported an unchanged or updated program")
	}
	write("three")
	r.checkProgram(exe, "0.12.1")
	if r.Queued() != 1 {
		t.Error("a changed program was not noticed")
	}
}

func TestDetailedStepsHaveTheirOwnQueueAndEnd(t *testing.T) {
	ctx := context.Background()
	r, now := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true}}
	if _, err := r.Choose(ctx, f, true); err != nil {
		t.Fatal(err)
	}
	// errors only: no step is kept, and an older server is never sent the choice of a level it would not know
	r.Stage(Stage{Step: DetailScan})
	if len(r.steps(r.cache()).Steps) != 0 || r.Detailed() {
		t.Fatal("a step was kept at the errors level")
	}
	if _, err := r.SetLevel(ctx, f, LevelDetailed); !errors.Is(err, ErrNoLevels) {
		t.Fatalf("older server: %v", err)
	}
	f.state.Levels, f.state.DetailUntil = true, now.Add(7*24*time.Hour).UnixMilli()
	s, err := r.Refresh(ctx, f)
	if err != nil || s.Level != LevelDetailed || !r.Detailed() {
		t.Fatal(s.Level, err)
	}
	for range maxSteps + 10 {
		r.Stage(Stage{Step: DetailScan, Found: Counts{Bookmarks: 200}})
	}
	r.Record(Obs{Step: StepPush, Code: CodeOffline})
	if len(r.steps(r.cache()).Steps) != maxSteps || r.Queued() != 1 {
		t.Fatalf("%d steps, %d events", len(r.steps(r.cache()).Steps), r.Queued())
	}
	*now = now.Add(time.Hour)
	r.Flush(ctx, f)
	if len(f.steps) != maxSteps || len(r.steps(r.cache()).Steps) != 0 || r.Queued() != 0 {
		t.Fatalf("sent %d steps, %d left, %d events left", len(f.steps), len(r.steps(r.cache()).Steps), r.Queued())
	}
	// the day's limit of steps drops them; it does not hold up anything
	r.Stage(Stage{Step: DetailScan})
	f.stepsErr = &api.APIError{Status: 429}
	*now = now.Add(time.Hour)
	r.Flush(ctx, f)
	if len(r.steps(r.cache()).Steps) != 0 || r.cache().Fails != 0 {
		t.Fatal("kept steps over the limit")
	}
	// after 7 days the computer stops by itself, also without the server
	*now = now.Add(8 * 24 * time.Hour)
	r.Stage(Stage{Step: DetailScan})
	if r.Detailed() || len(r.steps(r.cache()).Steps) != 0 || !r.Active() || r.Cached().Level != LevelErrors {
		t.Fatal("detailed did not end")
	}
}

// At the detailed level the first start of a new version is the last step of its update.
func TestNewVersionStartedIsAStep(t *testing.T) {
	r, now := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true, Levels: true, Choice: Yes, DetailUntil: now.Add(time.Hour).UnixMilli()}}
	if _, err := r.Refresh(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	exe := t.TempDir() + "/foxsync"
	if err := os.WriteFile(exe, []byte("one"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.checkProgram(exe, "0.13.0-b.3")
	r.checkProgram(exe, "0.13.0-b.4")
	if q := r.steps(r.cache()).Steps; len(q) != 1 || q[0].Step != DetailUpdateRestart {
		t.Fatalf("%+v", q)
	}
}
