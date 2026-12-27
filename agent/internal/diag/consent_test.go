package diag

// Consent and its limits: nothing goes out unless there is a yes now, for this server, this account and what was
// collected under it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"foxsync/internal/api"
)

// The queue made for an account on one server must not go to another server.
func TestQueueDoesNotFollowToAnotherServer(t *testing.T) {
	ctx := context.Background()
	r, now := rec(t)
	r.Choose(ctx, &fake{state: api.DiagState{ServerOn: true, Account: "a"}}, true)
	for range 14 {
		r.Record(obs)
	}
	// the computer is connected to another server now (enroll --force --server B, "Another server" in the setup), whose
	// account answered yes long ago on another computer
	b := &Recorder{dir: r.dir, server: "https://other.example.org", now: r.now}
	f := &fake{state: api.DiagState{ServerOn: true, Choice: Yes, Account: "b"}}
	*now = now.Add(time.Hour)
	b.Flush(ctx, f)
	if len(f.received) != 0 {
		t.Errorf("the other server received what was queued for the first one: %v", f.received)
	}
}

// yes, failures, no on the website, yes again on the website, all while this computer sleeps: what was collected before
// the no must not go out (the website said "Choosing Don't send also deletes what was sent").
func TestWithdrawnYesThenYesAgain(t *testing.T) {
	ctx := context.Background()
	r, now := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true, Account: "a"}}
	r.Choose(ctx, f, true)
	r.Record(obs)
	before := now.Unix()
	*now = now.Add(24 * time.Hour)
	f.say(No)
	*now = now.Add(24 * time.Hour)
	f.say(Yes)
	*now = now.Add(24 * time.Hour)
	r.Flush(ctx, f)
	for _, e := range f.received {
		if strings.Contains(e, fmt.Sprint(before)) {
			t.Errorf("an event from before the no was sent after the second yes: %s", e)
		}
	}
}

// Record looks at the answer before it takes the lock and not again after it.
func TestRecordAfterANo(t *testing.T) {
	ctx := context.Background()
	r, now := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true, Account: "a"}}
	r.Choose(ctx, f, true)
	unlock, err := r.lock()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); r.Record(obs) }()
	time.Sleep(30 * time.Millisecond) // it has read "yes" and waits for the lock
	// what learn does for a no given in the app, inside the lock
	c := r.cache()
	c.Choice = No
	_ = r.write("state.json", c)
	os.Remove(r.path("queue.json"))
	unlock()
	wg.Wait()
	if n := r.Queued(); n != 0 {
		t.Errorf("queued %d after the no", n)
	}
	f.say(Yes) // weeks later
	*now = now.Add(500 * time.Hour)
	r.Refresh(ctx, f)
	*now = now.Add(time.Hour)
	r.Flush(ctx, f)
	if len(f.received) != 0 {
		t.Errorf("and it is sent after a later yes: %v", f.received)
	}
}

// When the folder cannot be written (disk full, read-only) after the queue was, nothing remembers that the batch was sent.
func TestUnwritableFolderSendsForever(t *testing.T) {
	ctx := context.Background()
	r, now := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true, Account: "a"}}
	r.Choose(ctx, f, true)
	r.Record(obs)
	if err := os.Chmod(r.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(r.dir, 0o700)
	asked := f.asked
	for range 20 { // ten minutes of rounds
		*now = now.Add(30 * time.Second)
		r.Flush(ctx, f)
	}
	if len(f.received) > 2 {
		t.Errorf("10 minutes, one event: sent %d times, %d state requests", len(f.received), f.asked-asked)
	}
}

// The wall clock was wrong once (a year ahead) and then put right.
func TestClockJump(t *testing.T) {
	ctx := context.Background()
	r, now := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true, Account: "a"}}
	*now = now.Add(365 * 24 * time.Hour)
	r.Choose(ctx, f, true)
	r.Record(obs)
	r.Flush(ctx, f)
	*now = now.Add(-365 * 24 * time.Hour)
	f.received = nil
	for range 60 {
		*now = now.Add(24 * time.Hour)
		r.Record(obs)
		r.Flush(ctx, f)
	}
	if len(f.received) == 0 {
		t.Error("60 days of failures and nothing sent: next_send lies a year ahead")
	}
}

// Damaged files, and text where only numbers belong, let nothing out.
func TestDamagedFiles(t *testing.T) {
	ctx := context.Background()
	for name, content := range map[string]string{
		"garbage": "\x00\x01garbage", "empty": "", "null": "null", "nulls": "[null,null]", "object": `{"a":1}`,
		"negative": `[{"step":"push","code":"other","count":-1}]`, "text in fields": `[{"step":"/home/alice","code":"see https://x","version":"alice","os":"alice-pc","browser":"Alice","count":3,"time":1800000000,"note":"/home/alice"}]`,
		"deep": strings.Repeat("[", 100000),
	} {
		r, now := rec(t)
		f := &fake{state: api.DiagState{ServerOn: true, Account: "a"}}
		r.Choose(ctx, f, true)
		os.WriteFile(r.path("queue.json"), []byte(content), 0o600)
		os.WriteFile(r.path("sent.json"), []byte(content), 0o600)
		r.Record(obs)
		*now = now.Add(time.Hour)
		r.Flush(ctx, f)
		all := strings.ToLower(strings.Join(f.received, " "))
		if strings.Contains(all, "alice") || !strings.Contains(all, "disk_full") {
			t.Errorf("%s: %v", name, f.received)
		}
	}
}

func TestHugeQueueFile(t *testing.T) {
	r, _ := rec(t)
	r.Choose(context.Background(), &fake{state: api.DiagState{ServerOn: true}}, true)
	p := r.path("queue.json")
	os.WriteFile(p, nil, 0o600)
	os.Truncate(p, 400<<20) // sparse
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	r.Record(obs)
	runtime.ReadMemStats(&b)
	if got := (b.TotalAlloc - a.TotalAlloc) >> 20; got > 10 {
		t.Errorf("a 400 MB queue file is read into memory whole before its size is looked at: %d MB", got)
	}
}

// A crash from before the yes is not to be reported after it.
func TestCrashBeforeTheYes(t *testing.T) {
	r, _ := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true, Account: "a"}}
	r.Refresh(context.Background(), f) // not answered
	os.WriteFile(r.path("crash.log"), []byte("panic: open /home/alice/x\n"), 0o600)
	r.Choose(context.Background(), f, true) // answered in the app while the background sync is down
	end := r.Started()
	end()
	if r.Queued() != 0 {
		b, _ := os.ReadFile(r.path("queue.json"))
		t.Errorf("reported: %s", b)
	}
}

// Windows: the daemon is foxsyncw.exe from the logon task and foxsync.exe when started from a terminal or as a fallback.
// Both files are of one version and have different bytes (-H windowsgui).
func TestTwoProgramsOfOneVersion(t *testing.T) {
	r, _ := rec(t)
	r.Choose(context.Background(), &fake{state: api.DiagState{ServerOn: true}}, true)
	d := t.TempDir()
	gui, con := filepath.Join(d, "foxsyncw.exe"), filepath.Join(d, "foxsync.exe")
	os.WriteFile(gui, []byte("gui"), 0o700)
	os.WriteFile(con, []byte("console"), 0o700)
	r.checkProgram(gui, "0.12.0-b.7")
	r.checkProgram(con, "0.12.0-b.7")
	r.checkProgram(gui, "0.12.0-b.7")
	if r.Queued() != 0 {
		b, _ := os.ReadFile(r.path("queue.json"))
		t.Errorf("nothing changed, reported: %s", b)
	}
}

// ---- the rest checks what should hold ----

// Whatever error text there is, the wire form holds listed values and numbers only.
func TestWireFormIsClosed(t *testing.T) {
	r, _ := rec(t)
	r.Choose(context.Background(), &fake{state: api.DiagState{ServerOn: true}}, true)
	secret := "open /home/alice/.mozilla/abc.default/prefs.js on DESKTOP: https://bank.example.org token fsa_x"
	for _, e := range []error{errors.New(secret), fmt.Errorf("%s: %w", secret, os.ErrPermission), &api.APIError{Status: 999, Code: secret}, errors.Join(errors.New(secret), os.ErrNotExist)} {
		r.Record(Obs{Step: StepSync, Code: Classify(e), Browser: ParseBrowser(secret), Kind: ParseKind(secret), Count: -5, Files: -1, Bytes: -1, Duration: -1})
	}
	allowed := map[string]bool{}
	for _, l := range [][]string{stepNames, codeNames, kindNames, browserNames, osNames, archNames} {
		for _, v := range l {
			allowed[v] = true
		}
	}
	b, _ := os.ReadFile(r.path("queue.json"))
	var file struct {
		Events []map[string]any `json:"events"`
	}
	got := []map[string]any(nil)
	if err := json.Unmarshal(b, &file); err != nil || len(file.Events) == 0 {
		t.Fatal(err, string(b))
	}
	got = file.Events
	for _, e := range got {
		for k, v := range e {
			s, isText := v.(string)
			if isText && !allowed[s] && k != "version" && k != "os_version" {
				t.Errorf("%s = %q", k, s)
			}
		}
	}
	if strings.Contains(string(b), "alice") || strings.Contains(string(b), "bank") {
		t.Error(string(b))
	}
}

func TestManyWritersAtOnce(t *testing.T) {
	r, _ := rec(t)
	r.Choose(context.Background(), &fake{state: api.DiagState{ServerOn: true}}, true)
	var wg sync.WaitGroup
	start := time.Now()
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				r.Record(obs)
			}
		}()
	}
	wg.Wait()
	q := r.queue(r.cache()).Events
	if len(q) != 1 || q[0].Count > 200 {
		t.Fatalf("%+v", q)
	}
	t.Logf("200 records by 8 writers: %d counted, %v", q[0].Count, time.Since(start))
}

func TestHeldLockCostsLittle(t *testing.T) {
	r, _ := rec(t)
	r.Choose(context.Background(), &fake{state: api.DiagState{ServerOn: true}}, true)
	unlock, _ := r.lock()
	defer unlock()
	s := time.Now()
	r.Record(obs)
	if d := time.Since(s); d > 300*time.Millisecond {
		t.Errorf("a held lock costs %v", d)
	}
}

// A queue.json that cannot be written must not mean that what was sent is sent again.
func TestSentOnceWhenTheQueueCannotBeWritten(t *testing.T) {
	ctx := context.Background()
	r, now := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true}}
	r.Choose(ctx, f, true)
	r.Record(obs)
	failWrite = func(n string) bool { return n == "queue.json" }
	defer func() { failWrite = nil }()
	for range 20 {
		*now = now.Add(10 * time.Minute)
		r.Flush(ctx, f)
	}
	if len(f.received) != 1 {
		t.Fatalf("sent %d times: %v", len(f.received), f.received)
	}
	// written again, and it happened once more: only that once goes out, under another number
	failWrite = nil
	r.Record(obs)
	*now = now.Add(10 * time.Minute)
	r.Flush(ctx, f)
	if len(f.received) != 2 || !strings.Contains(f.received[1], `"count":1,`) || r.Queued() != 0 {
		t.Errorf("after the folder works again: %v, queued %d", f.received, r.Queued())
	}
}

// When the next turn cannot be written down, nothing is sent: after a restart nobody would know of it.
func TestNothingSentWhenTheTurnCannotBeWritten(t *testing.T) {
	ctx := context.Background()
	r, now := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true}}
	r.Choose(ctx, f, true)
	r.Record(obs)
	failWrite = func(n string) bool { return n == "state.json" }
	defer func() { failWrite = nil }()
	asked := f.asked
	for range 20 {
		*now = now.Add(30 * time.Second)
		r.Flush(ctx, f)
	}
	if len(f.received) != 0 {
		t.Errorf("sent %v", f.received)
	}
	if f.asked-asked > 3 {
		t.Errorf("asked %d times in 10 minutes", f.asked-asked)
	}
	// a no that cannot be written down leaves no readable yes behind
	f.say(No)
	*now = now.Add(time.Hour)
	r.Refresh(ctx, f)
	if r.Active() {
		t.Error("still collecting after a no")
	}
}

// The same event sent again (the program ended before it was taken out of the queue) has the same number.
func TestResentEventKeepsItsNumber(t *testing.T) {
	ctx := context.Background()
	r, now := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true}}
	r.Choose(ctx, f, true)
	r.Record(obs)
	failWrite = func(n string) bool { return n == "queue.json" }
	defer func() { failWrite = nil }()
	*now = now.Add(time.Hour)
	r.Flush(ctx, f)
	memMu.Lock()
	delete(mem, r.dir) // a new process
	memMu.Unlock()
	*now = now.Add(time.Hour)
	r.Flush(ctx, f)
	if len(f.received) != 2 || f.received[0] != f.received[1] || !strings.Contains(f.received[0], `"id":`) {
		t.Errorf("%v", f.received)
	}
}

// A yes that names no account or no answer is no yes.
func TestAYesMustSayWhich(t *testing.T) {
	r, _ := rec(t)
	for _, c := range []cache{{Account: "a"}, {Answered: 1}} {
		c.Server, c.Available, c.ServerOn, c.Choice = r.server, true, true, Yes
		unlock, err := r.lock()
		if err != nil {
			t.Fatal(err)
		}
		_ = r.write("state.json", c)
		unlock()
		r.Record(obs)
		if r.Queued() != 0 || r.Active() {
			t.Errorf("%+v counts as a yes", c)
		}
	}
}

// A client made for the server the computer was connected to before is not asked.
func TestClientOfAnotherServer(t *testing.T) {
	r, _ := rec(t)
	u, err := api.ParseServer("https://old.example.org")
	if err != nil {
		t.Fatal(err)
	}
	if r.sameServer(api.New(u, nil)) {
		t.Error("the old server's client is used")
	}
	if _, err := r.Choose(context.Background(), api.New(u, nil), true); err == nil {
		t.Error("an answer was taken from it")
	}
}

// A crash after the yes is reported, once.
func TestCrashAfterTheYes(t *testing.T) {
	r, now := rec(t)
	f := &fake{state: api.DiagState{ServerOn: true}}
	r.Choose(context.Background(), f, true)
	os.WriteFile(r.path("crash.log"), []byte("panic\n"), 0o600)
	when := now.Add(time.Minute)
	os.Chtimes(r.path("crash.log"), when, when)
	r.Started()()
	if r.Queued() != 1 {
		t.Errorf("queued %d", r.Queued())
	}
	// switched off: no copy of a trace is kept
	f.say(No)
	*now = now.Add(time.Hour)
	r.Refresh(context.Background(), f)
	r.Watch()
	if _, err := os.Stat(r.path("crash.log")); err == nil {
		t.Error("crash.log without a yes")
	}
}

// A server without the module is asked again after a day, not sooner.
func TestNoModuleIsAskedOnceADay(t *testing.T) {
	r, now := rec(t)
	f := &fake{gone: true}
	r.Flush(context.Background(), f)
	for _, step := range []time.Duration{17 * time.Hour, 6 * time.Hour} {
		*now = now.Add(step)
		r.Flush(context.Background(), f)
	}
	if f.asked != 1 {
		t.Errorf("asked %d times within 23 hours", f.asked)
	}
	*now = now.Add(2 * time.Hour)
	r.Flush(context.Background(), f)
	if f.asked != 2 {
		t.Errorf("asked %d times after 25 hours", f.asked)
	}
}
