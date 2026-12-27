package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"foxsync/internal/engine"
	"foxsync/internal/state"
)

// A made-up server: no@ was refused before, shared@ is an address of somebody else's account.
func inviteServer(t *testing.T) *engine.Engine {
	t.Helper()
	e := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write([]byte(`{"invites":[],"total":0,"mail_ready":true,"list":{"configured":true}}`))
			return
		}
		var in struct {
			People []struct {
				Email   string `json:"email"`
				Refused bool   `json:"invite_refused"`
			} `json:"people"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		out := []map[string]string{}
		for _, p := range in.People {
			res := map[string]string{"email": p.Email, "result": "added"}
			switch {
			case p.Email == "no@example.org" && !p.Refused:
				res["result"], res["denied"] = "denied", p.Email
			case p.Email == "shared@example.org":
				res["result"], res["with"], res["account"] = "conflict", "anna@example.org", "Anna\x1b[2J"
			}
			out = append(out, res)
		}
		json.NewEncoder(w).Encode(map[string]any{"results": out})
	})
	e.Cfg = &state.Config{Server: "https://example.org"}
	return e
}

func inviteRun(e *engine.Engine, args ...string) (string, error) {
	var out bytes.Buffer
	err := cmdAdminInvite(context.Background(), e, args, &out)
	return out.String(), err
}

func TestAdminInviteAsksAboutSomebodyRefusedBefore(t *testing.T) {
	e := inviteServer(t)
	stdin, canAsk := inviteStdin, inviteCanAsk
	defer func() { inviteStdin, inviteCanAsk = stdin, canAsk }()

	// nobody to ask: said, not invited, and the exit status says so
	inviteCanAsk = func() bool { return false }
	out, err := inviteRun(e, "no@example.org")
	if err == nil || !strings.Contains(out, "refused before") || !strings.Contains(out, "--refused-too") {
		t.Fatalf("%v %q", err, out)
	}
	out, err = inviteRun(e, "--refused-too", "no@example.org")
	if err != nil || !strings.Contains(out, "no@example.org: invited") {
		t.Fatalf("%v %q", err, out)
	}

	inviteCanAsk = func() bool { return true }
	for answer, want := range map[string]string{"yes\n": "no@example.org: invited", "\n": "not invited"} {
		inviteStdin = io.Reader(strings.NewReader(answer))
		out, _ = inviteRun(e, "no@example.org")
		if !strings.Contains(out, "Invite anyway?") || !strings.Contains(out, want) {
			t.Fatalf("%q: %q", answer, out)
		}
	}
}

func TestAdminInviteNamesWhoseAnAddressIs(t *testing.T) {
	out, err := inviteRun(inviteServer(t), "shared@example.org")
	if err == nil || !strings.Contains(out, "used by the account") || !strings.Contains(out, "anna@example.org") || strings.Contains(out, "\x1b") {
		t.Fatalf("%v %q", err, out)
	}
}
