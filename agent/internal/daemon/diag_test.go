package daemon

// A stop in the middle of a request is not a failure.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/diag"
	"foxsync/internal/engine"
	"foxsync/internal/state"
)

func TestDiagStopIsNoFailure(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveConfig(&state.Config{Server: "https://example.org", DeviceID: "x"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(st.Env.DataDir, "diag")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"server":"https://example.org","available":true,"server_on":true,"choice":"on","account":"a","answered":1}`), 0o600)
	d := New(st, Options{})
	d.diagFailed(diag.StepKey, errors.New("x")) // the setup of this test records
	if diag.For(st).Queued() != 1 {
		t.Fatal("nothing is recorded at all")
	}
	os.Remove(filepath.Join(dir, "queue.json"))
	d.diagFailed(diag.StepSync, &url.Error{Op: "Get", URL: "https://example.org", Err: context.Canceled})
	d.diagFailed(diag.StepKey, fmt.Errorf("heads: %w", context.Canceled))
	if n := diag.For(st).Queued(); n != 0 {
		b, _ := os.ReadFile(filepath.Join(dir, "queue.json"))
		t.Errorf("%d events for a stop: %s", n, b)
	}
}

// diagComputer is a connected computer whose account said yes; queued reads what waits.
func diagComputer(t *testing.T, server string) (*state.State, func() []string) {
	t.Helper()
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveConfig(&state.Config{Server: server, DeviceID: "x"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(st.Env.DataDir, "diag")
	os.MkdirAll(dir, 0o700)
	b, _ := json.Marshal(map[string]any{"server": server, "available": true, "server_on": true, "choice": "on", "account": "a", "answered": 1})
	os.WriteFile(filepath.Join(dir, "state.json"), b, 0o600)
	return st, func() []string {
		var q struct{ Events []struct{ Step, Code string } }
		b, _ := os.ReadFile(filepath.Join(dir, "queue.json"))
		_ = json.Unmarshal(b, &q)
		var out []string
		for _, e := range q.Events {
			out = append(out, e.Step+":"+e.Code)
		}
		return out
	}
}

// A refused login while the background sync starts is one event.
func TestDiagRefusedLoginIsOneEvent(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_RETRY_MS", "1")
	st, queued := diagComputer(t, "https://example.org")
	d := New(st, Options{OpenEngine: func(context.Context) (*engine.Engine, error) {
		return nil, &api.APIError{Status: 401, Code: "unauthorized"}
	}})
	d.engine(context.Background())
	if got := queued(); !slices.Equal(got, []string{"login:login_refused"}) {
		t.Errorf("%v", got)
	}
}

type oneToken struct{}

func (oneToken) Load() (string, error) { return "fsr_" + strings.Repeat("A", 43), nil }
func (oneToken) Save(string) error     { return nil }
func (oneToken) Lock() (func(), error) { return func() {}, nil }

// A server that never answers the diagnostics request holds up nothing.
func TestDiagRequestRunsBesideTheSync(t *testing.T) {
	asked, release := make(chan struct{}, 8), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token" {
			json.NewEncoder(w).Encode(map[string]any{"access_token": "fsa_" + strings.Repeat("A", 43), "expires_in": 900, "refresh_token": "fsr_" + strings.Repeat("A", 43)})
			return
		}
		asked <- struct{}{}
		<-release
	}))
	defer srv.Close()
	defer close(release)
	st, _ := diagComputer(t, srv.URL)
	diag.For(st).Record(diag.Obs{Step: diag.StepPush, Code: diag.CodeOffline})
	u, err := api.ParseServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	d := New(st, Options{})
	d.eng = &engine.Engine{API: api.New(u, oneToken{})}
	ctx, cancel := context.WithCancel(context.Background())
	start := time.Now()
	d.diagSend(ctx)
	d.diagSend(ctx) // one at a time
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the background sync stood still for %v", took)
	}
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Error("nothing was asked")
	}
	cancel()
	d.diagWait.Wait()
	if len(asked) != 0 {
		t.Error("two requests at once")
	}
}
