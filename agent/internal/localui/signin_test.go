package localui

import (
	"context"
	"strings"
	"testing"

	"foxsync/internal/service"
	"foxsync/internal/state"
)

// The answer to "Start foxsync when I sign in" reaches the program, and the status says how things stand.
func TestSignInEndpoint(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	now := service.SignIn{}
	var got []bool
	srv := newTestServer(t, st, Options{
		SignIn:    func() service.SignIn { return now },
		SetSignIn: func(on bool) error { got = append(got, on); now = service.SignIn{Asked: true, Want: on}; return nil },
	})
	defer srv.ln.Close()
	go srv.Run(context.Background())
	defer srv.Stop()
	hdr := map[string]string{"Authorization": "Bearer " + srv.Token, "Content-Type": "application/json"}
	status := func() string {
		_, body := do(t, srv, "GET", "/local-api/status", hdr, "")
		return body
	}
	if b := status(); !strings.Contains(b, `"asked":false`) {
		t.Fatalf("status lacks the question: %s", b)
	}
	if resp, body := do(t, srv, "POST", "/local-api/signin", hdr, `{}`); resp.StatusCode != 400 || len(got) != 0 {
		t.Fatalf("no answer must change nothing: %d %s", resp.StatusCode, body)
	}
	if resp, body := do(t, srv, "POST", "/local-api/signin", hdr, `{"on":false}`); resp.StatusCode != 200 || len(got) != 1 || got[0] {
		t.Fatalf("%d %s %v", resp.StatusCode, body, got)
	}
	if b := status(); !strings.Contains(b, `"asked":true`) {
		t.Fatalf("the answer is not in the status: %s", b)
	}
}
