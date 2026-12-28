package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/diag"
	"foxsync/internal/state"
)

type diagServer struct{ chosen chan bool }

func (s diagServer) DiagState(context.Context) (*api.DiagState, error) {
	return &api.DiagState{ServerOn: true, Account: "a"}, nil
}
func (s diagServer) DiagChoice(ctx context.Context, on bool, _ bool) (*api.DiagState, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	s.chosen <- on
	return &api.DiagState{ServerOn: true, Account: "a", Choice: diag.Yes, Answered: 1}, nil
}
func (s diagServer) DiagDecline(ctx context.Context) (*api.DiagState, error)   { return nil, ctx.Err() }
func (s diagServer) DiagSteps(context.Context, int64, []json.RawMessage) error { return nil }
func (s diagServer) DiagSend(context.Context, int64, []json.RawMessage) error  { return nil }

func diagHome(t *testing.T) *state.State {
	t.Helper()
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveConfig(&state.Config{Server: "https://example.org", DeviceID: "x"}); err != nil {
		t.Fatal(err)
	}
	return st
}

// The person may take longer than the server is given.
func TestDiagQuestionAnsweredSlowly(t *testing.T) {
	defer func(d time.Duration) { diagLimit = d }(diagLimit)
	diagLimit = 50 * time.Millisecond
	r := diag.For(diagHome(t))
	s := diagServer{make(chan bool, 1)}
	in, type_ := io.Pipe()
	go func() { time.Sleep(200 * time.Millisecond); type_.Write([]byte("1\n")) }()
	var out strings.Builder
	if err := diagQuestion(context.Background(), r, s, in, &out); err != nil {
		t.Fatal(err)
	}
	if len(s.chosen) != 1 || strings.Contains(out.String(), "could not be saved") {
		t.Errorf("not saved: %s", out.String())
	}
}

// Ctrl+C at the question ends it.
func TestDiagQuestionInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	in, _ := io.Pipe() // nothing is ever typed
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	done := make(chan error, 1)
	r := diag.For(diagHome(t))
	go func() { done <- diagQuestion(ctx, r, diagServer{make(chan bool, 1)}, in, io.Discard) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for the answer")
	}
}

// The question names everything that is sent and who sees it.
func TestDiagTextNamesEverything(t *testing.T) {
	text := strings.Join(strings.Fields(diagWhat), " ")
	for _, want := range []string{"conflict", "what kind of thing", "how many", "name of the computer", "your account", "administrator", "random number"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not said: %s", want, text)
		}
	}
}

// A failed check for an update is not a failed installation.
func TestDiagUpdateCheckIsItsOwnStep(t *testing.T) {
	st := diagHome(t)
	dir := filepath.Join(st.Env.DataDir, "diag")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"server":"https://example.org","available":true,"server_on":true,"choice":"on","account":"a","answered":1}`), 0o600)
	diagUpdated(st, []string{"--check"}, errors.New("x"))
	b, _ := os.ReadFile(filepath.Join(dir, "queue.json"))
	if !strings.Contains(string(b), `"step":"update_check"`) || strings.Contains(string(b), "update_install") {
		t.Errorf("%s", b)
	}
}

func TestAdminDiagnosticsIsShort(t *testing.T) {
	var steps []json.RawMessage
	for i := range 100 {
		steps = append(steps, json.RawMessage(fmt.Sprintf(`{"computer":"PC%d","at":%d,"step":"scan","layer":"none","result":"ok","code":"","found":{"bookmarks":200},"duration_ms":%d}`, i%50, i, 100+i)))
	}
	steps = append(steps, json.RawMessage(`{"computer":"DESKTOP","at":1,"step":"upload","layer":"common","result":"ok","code":""}`))
	errs := []json.RawMessage{json.RawMessage(`{"computer":"Work","at":1,"step":"push","code":"offline","count":3}`)}
	rows, err := diagGroup(errs, steps)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 52 || rows[0].Computer != "Work" || rows[0].Times != 3 {
		t.Fatalf("%d rows, first %+v", len(rows), rows[0])
	}
	for _, r := range rows {
		if r.Computer == "PC0" && (r.Times != 2 || r.Found["bookmarks"] != 200 || r.Avg["duration_ms"] != 125) {
			t.Errorf("grouped: %+v", r)
		}
		if r.Computer == "DESKTOP" && !strings.Contains(r.line(), "upload/common ok x1") {
			t.Errorf("line: %s", r.line())
		}
		if r.Computer == "DESKTOP" && !strings.Contains(r.line(), "up nothing") {
			t.Errorf("an upload of nothing is not said: %s", r.line())
		}
	}
}
