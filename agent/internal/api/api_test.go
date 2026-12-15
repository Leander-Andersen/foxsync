package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func tok(prefix string, n byte) string { return prefix + strings.Repeat(string('A'+n), 43) }

func TestParseServer(t *testing.T) {
	ok := []string{"https://foxsync.isame12.no", "http://localhost:8787", "http://127.0.0.1:8799/", "http://[::1]:80"}
	bad := []string{"http://example.com", "ftp://x", "https://u:p@example.com", "", "example.com", "http://127.0.0.1.evil.com"}
	for _, s := range ok {
		if _, err := ParseServer(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	for _, s := range bad {
		if _, err := ParseServer(s); err == nil {
			t.Errorf("%s accepted", s)
		}
	}
}

type memStore struct {
	mu    sync.Mutex
	tok   string
	saved []string
}

func (m *memStore) Load() (string, error) { return m.tok, nil }
func (m *memStore) Save(t string) error   { m.tok = t; m.saved = append(m.saved, t); return nil }
func (m *memStore) Lock() (func(), error) { m.mu.Lock(); return m.mu.Unlock, nil }

// The rotated refresh token must be persisted before the new access token is used for any request.
func TestRefreshPersistedBeforeAccessUse(t *testing.T) {
	store := &memStore{tok: tok("fsr_", 0)}
	gen := 0
	var order []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token":
			var in map[string]string
			json.NewDecoder(r.Body).Decode(&in)
			if in["refresh_token"] != store.tok {
				t.Errorf("refresh token reuse: sent %q, current %q", in["refresh_token"], store.tok)
			}
			gen++
			order = append(order, "token")
			json.NewEncoder(w).Encode(map[string]any{"access_token": tok("fsa_", byte(gen)), "expires_in": 900, "refresh_token": tok("fsr_", byte(gen))})
		case "/api/me":
			order = append(order, "me:"+strings.TrimPrefix(r.Header.Get("authorization"), "Bearer ")[4:6]+" saved="+itoa(len(store.saved)))
			if r.Header.Get("authorization") != "Bearer "+tok("fsa_", 2) { // first access token was "expired"
				w.WriteHeader(401)
				w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			w.Write([]byte(`{"device":{"id":"01M8MAKR8DJFG5V2H6KPQTH72W","name":"x","pubkey":"p"},"wrapped_key":null}`))
		}
	}))
	defer srv.Close()
	base, _ := ParseServer(srv.URL)
	c := New(base, store)
	if _, err := c.Me(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gen != 2 || len(store.saved) != 2 {
		t.Fatalf("gen=%d saved=%d order=%v", gen, len(store.saved), order)
	}
	// every use of an access token happened after that rotation was saved
	if order[1] != "me:BB saved=1" || order[3] != "me:CC saved=2" {
		t.Fatalf("order %v", order)
	}
	if store.tok != tok("fsr_", 2) {
		t.Fatal("latest refresh token not stored")
	}
}

func itoa(n int) string { return string(rune('0' + n)) }

func TestConflictCarriesHead(t *testing.T) {
	store := &memStore{tok: tok("fsr_", 0)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token" {
			json.NewEncoder(w).Encode(map[string]any{"access_token": tok("fsa_", 1), "expires_in": 900, "refresh_token": tok("fsr_", 1)})
			return
		}
		w.WriteHeader(409)
		w.Write([]byte(`{"error":"conflict","head":"01M8MAKX4XF8CT75QJVYGWRGE1"}`))
	}))
	defer srv.Close()
	base, _ := ParseServer(srv.URL)
	c := New(base, store)
	_, err := c.Commit(context.Background(), "01M8MAKX4XF8CT75QJVYGWRGE1", "common", CommitReq{ManifestBlob: strings.Repeat("a", 64)})
	ae, ok := err.(*APIError)
	if !ok || ae.Status != 409 || ae.Head == nil || *ae.Head != "01M8MAKX4XF8CT75QJVYGWRGE1" {
		t.Fatalf("%#v", err)
	}
}

func TestPutBases(t *testing.T) {
	store := &memStore{tok: tok("fsr_", 0)}
	var got struct {
		Method string
		Path   string
		Body   map[string][]BaseReport
	}
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token" {
			json.NewEncoder(w).Encode(map[string]any{"access_token": tok("fsa_", 1), "expires_in": 900, "refresh_token": tok("fsr_", 1)})
			return
		}
		got.Method, got.Path = r.Method, r.URL.Path
		json.NewDecoder(r.Body).Decode(&got.Body)
		w.WriteHeader(status)
		w.Write([]byte(`{"ok":true,"count":1}`))
	}))
	defer srv.Close()
	base, _ := ParseServer(srv.URL)
	c := New(base, store)
	b := []BaseReport{{ProfileID: "01M8MAKX4XF8CT75QJVYGWRGE1", Layer: "common", SnapshotID: "01M8MAKX4XF8CT75QJVYGWRGE2"}}
	if err := c.PutBases(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	if got.Method != "PUT" || got.Path != "/api/bases" || len(got.Body["bases"]) != 1 || got.Body["bases"][0] != b[0] {
		t.Fatalf("%#v", got)
	}
	if err := c.PutBases(context.Background(), nil); err != nil || len(got.Body["bases"]) != 0 || got.Body["bases"] == nil {
		t.Fatalf("an empty set must be sent as []: %v %#v", err, got)
	}
	for _, st := range []int{404, 405} {
		status = st
		if err := c.PutBases(context.Background(), b); !IsBasesUnsupported(err) {
			t.Fatalf("%d: %v", st, err)
		}
	}
	status = 400
	if err := c.PutBases(context.Background(), b); err == nil || IsBasesUnsupported(err) {
		t.Fatalf("a 400 is a real error: %v", err)
	}
}

// A caller that gives up while the token exchange runs must not leave the spent refresh token on disk: the server already
// rotated it, and reusing it would revoke the device.
func TestTokenExchangeOutlivesTheCallersDeadline(t *testing.T) {
	store := &memStore{tok: tok("fsr_", 0)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token":
			time.Sleep(300 * time.Millisecond) // the server commits the rotation, the answer is slow
			json.NewEncoder(w).Encode(map[string]any{"access_token": tok("fsa_", 1), "expires_in": 900, "refresh_token": tok("fsr_", 1)})
		case "/api/me":
			w.Write([]byte(`{"device":{"id":"01M8MAKR8DJFG5V2H6KPQTH72W","name":"x","pubkey":"p"},"wrapped_key":null}`))
		}
	}))
	defer srv.Close()
	base, _ := ParseServer(srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, _ = New(base, store).Me(ctx) // the caller's deadline passes during the exchange
	if store.tok != tok("fsr_", 1) {
		t.Fatalf("the rotated refresh token was not saved: still %q", store.tok)
	}
}
