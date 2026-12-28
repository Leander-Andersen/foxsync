package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/diag"
)

// diagYes gives the computer of an engine a yes to diagnostics.
func diagYes(t *testing.T, e *Engine) {
	t.Helper()
	if err := e.St.SaveConfig(e.Cfg); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.St.Env.DataDir, "diag")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"server": e.Cfg.Server, "available": true, "server_on": true, "choice": "on", "account": "a", "answered": 1})
	if err := os.WriteFile(filepath.Join(dir, "state.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// reported is what waits to be sent, as "step:code:count", and empties it.
func reported(t *testing.T, e *Engine) []string {
	t.Helper()
	p := filepath.Join(e.St.Env.DataDir, "diag", "queue.json")
	var q struct {
		Events []struct {
			Step, Code string
			Count      int
		}
	}
	if b, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(b, &q); err != nil {
			t.Fatal(err)
		}
	}
	os.Remove(p)
	var out []string
	for _, x := range q.Events {
		out = append(out, fmt.Sprintf("%s:%s:%d", x.Step, x.Code, x.Count))
	}
	slices.Sort(out)
	return out
}

func TestDiagOneFailureOneEvent(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_DIAG_SLOW_MS", "1")
	ctx := context.Background()
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	mk, _ := crypt.NewMasterKey()
	keys, _ := crypt.DeriveKeys(mk)
	e, m := newDevice(t, srv, keys, "A")
	diagYes(t, e)

	// an open browser is waited for, not a failure
	e.diagDone(ctx, diag.StepFirstTransfer, m, time.Now(), &ErrInUse{Why: "lock"}, nil, false)
	if got := reported(t, e); got != nil {
		t.Errorf("open browser: %v", got)
	}

	// a first transfer that fails in its push is one event, the first transfer's
	bad := errors.New("x")
	e.diagFirstTransfer(ctx, m, func(ctx context.Context) (*TransferResult, error) {
		e.diagDone(ctx, diag.StepPush, m, time.Now(), bad, nil, false)
		return nil, bad
	})
	if got := reported(t, e); !slices.Equal(got, []string{"first_transfer:other:1"}) {
		t.Errorf("failed first transfer: %v", got)
	}

	// one that gets over a failed apply keeps that event, and however long it took it is not "slow"
	e.diagFirstTransfer(ctx, m, func(ctx context.Context) (*TransferResult, error) {
		e.diagDone(ctx, diag.StepApply, m, time.Now().Add(-time.Hour), bad, nil, false)
		e.diagDone(ctx, diag.StepPush, m, time.Now().Add(-time.Hour), nil, nil, false)
		time.Sleep(5 * time.Millisecond)
		return &TransferResult{}, nil
	})
	if got := reported(t, e); !slices.Equal(got, []string{"apply:other:1"}) {
		t.Errorf("first transfer with a failed apply: %v", got)
	}
}

func TestDiagConflictCountedOnceAndFirstUploadNotSlow(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_DIAG_SLOW_MS", "1")
	ctx := context.Background()
	w := newCtWorld(t, 2)
	a, b := w.d[0], w.d[1]
	diagYes(t, a.e)
	diagYes(t, b.e)
	writePrefs(t, a.m, `"browser.startup.homepage", "https://example.org/1"`)
	if _, err := a.e.PushProfile(ctx, a.m); err != nil {
		t.Fatal(err)
	}
	if got := reported(t, a.e); got != nil {
		t.Errorf("a first upload was reported: %v", got)
	}
	writePrefs(t, b.m, `"browser.startup.homepage", "https://example.org/1"`)
	w.sync(1)
	writePrefs(t, a.m, `"browser.startup.homepage", "https://example.org/2"`)
	w.sync(0)
	writePrefs(t, b.m, `"browser.startup.homepage", "https://example.org/3"`)
	reported(t, b.e)
	if err := b.e.St.SaveConflictRules(map[string]string{"pref": "ask"}); err != nil {
		t.Fatal(err)
	}
	commits := 0
	w.srv.setFail(func(rw http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/common/commits") {
			return false
		}
		// the first is refused because the head moved, and the merge follows; the merge's own commit finds it moved again
		if commits++; commits != 2 {
			return false
		}
		p := strings.Split(r.URL.Path, "/")
		rw.WriteHeader(409)
		json.NewEncoder(rw).Encode(map[string]any{"error": "head_moved", "head": w.srv.heads[p[3]+"/"+p[5]]})
		return true
	})
	if o := b.e.SyncProfile(ctx, b.m); o.Err != nil {
		t.Fatal(o.Err)
	}
	got := reported(t, b.e)
	if commits < 3 || !slices.Contains(got, "merge:conflict:1") {
		t.Errorf("%d commits, reported %v", commits, got)
	}
}

// At the detailed level a sync says what it found and what it sent, also when nothing failed.
func TestDiagDetailedSteps(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	ctx := context.Background()
	w := newCtWorld(t, 1)
	a := w.d[0]
	diagYes(t, a.e)
	p := filepath.Join(a.e.St.Env.DataDir, "diag", "state.json")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	until := fmt.Sprintf(`{"levels":true,"detail_until":%d,`, time.Now().Add(time.Hour).UnixMilli())
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), "{", until, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	writePrefs(t, a.m, `"browser.startup.homepage", "https://private.example.org/alice"`, `"app.installation.timestamp", "1"`)
	if _, err := a.e.PushProfile(ctx, a.m); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(a.e.St.Env.DataDir, "diag", "steps.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"alice", "example.org", "homepage", "prefs.js", filepath.Base(a.m.Path)} {
		if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(word)) && word != "A" {
			t.Errorf("a step holds %q: %s", word, raw)
		}
	}
	var q struct{ Steps []diag.Stage }
	if err := json.Unmarshal(raw, &q); err != nil {
		t.Fatal(err)
	}
	seen := map[string]diag.Stage{}
	for i, s := range q.Steps {
		name, _ := s.Step.MarshalText()
		seen[string(name)] = s
		if s.Run != q.Steps[0].Run || s.Seq != uint32(i+1) {
			t.Errorf("step %d: run %d seq %d", i, s.Run, s.Seq)
		}
	}
	if seen["scan"].Found.Settings == 0 {
		t.Errorf("scan: %+v", seen["scan"])
	}
	up := seen["upload"]
	if up.Layer == diag.LayerNone {
		t.Errorf("an upload without its layer: %+v", up)
	}
	push, ok := seen["push"]
	if up.Uploaded == (diag.Counts{}) && up.Result == diag.ResultOK || !ok || push.Requests == 0 || push.Bytes == 0 {
		t.Errorf("upload %+v, push %+v", up, push)
	}
}
