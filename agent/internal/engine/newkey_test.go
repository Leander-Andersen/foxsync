package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/state"
)

// keyServer answers as the server of one account does; hasKey says, per /api/me call, whether the account has a key.
type keyServer struct {
	mu       sync.Mutex
	hasKey   func(call int) bool
	keyIDs   []string
	verified bool
	calls    int
	posted   []string
}

func (k *keyServer) start(t *testing.T) (*state.State, *api.Client) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.mu.Lock()
		defer k.mu.Unlock()
		var out any = map[string]any{"ok": true}
		switch {
		case r.URL.Path == "/api/token":
			out = map[string]any{"access_token": "fsa_" + strings.Repeat("a", 43), "refresh_token": "fsr_" + strings.Repeat("b", 43), "expires_in": 900}
		case r.URL.Path == "/api/me":
			k.calls++
			has := k.hasKey(k.calls)
			ids, unverified := []string{}, []string{}
			if has {
				ids = k.keyIDs
				if !k.verified {
					unverified = k.keyIDs
				}
			}
			out = map[string]any{"device": map[string]any{"id": "01BBBBBBBBBBBBBBBBBBBBBBB1"}, "keys": []any{},
				"account": map[string]any{"id": "01AAAAAAAAAAAAAAAAAAAAAAA1", "name": "Bob", "has_key": has, "key_ids": ids, "unverified_key_ids": unverified}}
		case r.Method == "POST":
			k.posted = append(k.posted, r.URL.Path)
			if r.URL.Path == "/api/keys" {
				w.WriteHeader(http.StatusCreated)
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RefreshStore().Save("fsr_" + strings.Repeat("c", 43)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateConfig(func(c *state.Config) error {
		c.Server, c.DeviceID = srv.URL, "01BBBBBBBBBBBBBBBBBBBBBBB1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	client, err := accountClient(st)
	if err != nil {
		t.Fatal(err)
	}
	return st, client
}

func oldKey(t *testing.T, st *state.State) (string, crypt.MasterKey) {
	t.Helper()
	mk, err := crypt.NewMasterKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := crypt.NewKeyID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddTrustedKey(id, mk, state.TrustCreated, ""); err != nil {
		t.Fatal(err)
	}
	return id, mk
}

// Connected again with a key the account no longer lists: the key step, not "all set", and it can make the new one.
func TestOnlyUnlistedKeys(t *testing.T) {
	k := &keyServer{hasKey: func(int) bool { return false }}
	st, client := k.start(t)
	old, _ := oldKey(t, st)
	cfg, _ := st.LoadConfig()
	ident, err := crypt.GenerateDeviceIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if err := persistEnrollment(st, cfg, cfg.Server, "DESKTOP", ident, &api.EnrollResult{DeviceID: cfg.DeviceID, RefreshToken: "fsr_" + strings.Repeat("d", 43)}); err != nil {
		t.Fatal(err)
	}
	if stage, err := SetupStage(st); err != nil || stage != StageKey {
		t.Fatalf("stage %q %v, want the key step", stage, err)
	}
	me, err := client.Me(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := setupKeys(context.Background(), st, client, ident, me, nil, EnrollOpts{Out: io.Discard, Err: io.Discard}); err != nil {
		t.Fatal(err)
	}
	if ids := st.KeyIDs(); len(ids) != 2 || !contains(ids, old) {
		t.Fatalf("keys %v: want the new one beside the old", ids)
	}
	if stage, _ := SetupStage(st); stage == StageKey {
		t.Fatal("still in the key step after making the key")
	}
}

// At the prompt, waiting for a share: a start over ends the wait and this computer makes the key.
func TestPromptNoticesStartOver(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_KEY_POLL_MS", "20")
	k := &keyServer{hasKey: func(call int) bool { return call < 3 }, keyIDs: []string{"01CCCCCCCCCCCCCCCCCCCCCCC1"}}
	st, client := k.start(t)
	ident, err := crypt.GenerateDeviceIdentity()
	if err != nil {
		t.Fatal(err)
	}
	me, err := client.Me(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	defer pw.Close()
	go func() { _, _ = io.WriteString(pw, "2\n") }()
	var out strings.Builder
	err = setupKeys(context.Background(), st, client, ident, me, nil, EnrollOpts{Out: &out, Err: io.Discard, In: pr, Interactive: true, WaitKey: 3 * time.Second})
	if err != nil || !st.HasKeys() || !strings.Contains(out.String(), "RECOVERY KEY") {
		t.Fatalf("err %v, output:\n%s", err, out.String())
	}
}

// Every question about the account names the keys held here, by id, so that the server does not take them for lost.
func TestMeNamesHeldKeys(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/me" {
			got = r.URL.Query().Get("held")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "fsa_" + strings.Repeat("a", 43), "refresh_token": "fsr_" + strings.Repeat("b", 43), "expires_in": 900,
			"device": map[string]any{"id": "01BBBBBBBBBBBBBBBBBBBBBBB1"}, "account": map[string]any{}})
	}))
	defer srv.Close()
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	id, _ := oldKey(t, st)
	if err := st.RefreshStore().Save("fsr_" + strings.Repeat("c", 43)); err != nil {
		t.Fatal(err)
	}
	base, err := api.ParseServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.New(base, st.RefreshStore()).Me(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got != id {
		t.Fatalf("held %q, want %q", got, id)
	}
}

// A key without a check value and no copy on the server: the computer proposes one for the owner to accept.
func TestProposesCheckValueWithoutCopy(t *testing.T) {
	var kid string
	k := &keyServer{hasKey: func(int) bool { return true }}
	st, client := k.start(t)
	kid, mk := oldKey(t, st)
	k.keyIDs = []string{kid}
	me, err := client.Me(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, issue := registerKey(context.Background(), client, "age1x", me, kid, mk)
	if len(k.posted) != 1 || k.posted[0] != "/api/keys/"+kid+"/verifier" {
		t.Fatalf("posted %v", k.posted)
	}
	if issue == nil || !strings.Contains(issue.Message, "/app/#/account") || !strings.Contains(issue.Message, "recovery key") {
		t.Fatalf("issue %+v", issue)
	}
}
