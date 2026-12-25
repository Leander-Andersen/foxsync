package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"foxsync/internal/state"
)

// Another account approved this computer only when it does not have the linked profiles (DESIGN section 91).
func TestCheckAccount(t *testing.T) {
	const mine, other, p1, p2 = "01AAAAAAAAAAAAAAAAAAAAAAA1", "01AAAAAAAAAAAAAAAAAAAAAAA2", "01BBBBBBBBBBBBBBBBBBBBBBB1", "01BBBBBBBBBBBBBBBBBBBBBBB2"
	for _, c := range []struct {
		name, stored, approver string
		known                  []string
		wantOther              bool
	}{
		{"same account", mine, mine, nil, false},
		{"merged into another account", mine, other, []string{p1}, false},
		{"another account", mine, other, []string{p2}, true},
		{"older version noted none, profiles known", "", other, []string{p1}, false},
		{"older version noted none, profiles unknown", "", other, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				list := []map[string]any{}
				for _, id := range c.known {
					list = append(list, map[string]any{"id": id, "name": "Work"})
				}
				var out any
				switch r.URL.Path {
				case "/api/token":
					out = map[string]any{"access_token": "fsa_" + strings.Repeat("a", 43), "refresh_token": "fsr_" + strings.Repeat("b", 43), "expires_in": 900}
				case "/api/me":
					out = map[string]any{"device": map[string]any{"id": p1}, "account": map[string]any{"id": c.approver, "name": "Bob", "key_ids": []string{}}}
				case "/api/profiles":
					out = map[string]any{"profiles": []any{}}
				case "/api/profiles/deleted":
					out = map[string]any{"profiles": list}
				}
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()
			t.Setenv("FOXSYNC_HOME", t.TempDir())
			st, err := state.Open()
			if err != nil {
				t.Fatal(err)
			}
			if err := st.RefreshStore().Save("fsr_" + strings.Repeat("c", 43)); err != nil {
				t.Fatal(err)
			}
			if _, err := st.UpdateConfig(func(cfg *state.Config) error {
				cfg.Server, cfg.DeviceID, cfg.AccountID, cfg.AccountCheck = srv.URL, p1, c.stored, true
				cfg.Mappings = []state.Mapping{{LogicalID: p1, Path: t.TempDir()}}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if stage, err := SetupStage(st); err != nil || stage != StageAccount {
				t.Fatalf("stage %q %v", stage, err)
			}
			err = CheckAccount(context.Background(), st)
			var oe *OtherAccountError
			if errors.As(err, &oe) != c.wantOther || (!c.wantOther && err != nil) {
				t.Fatalf("got %v", err)
			}
			cfg, _ := st.LoadConfig()
			if cfg.AccountCheck != c.wantOther || (!c.wantOther && cfg.AccountID != c.approver) || (c.wantOther && cfg.AccountID != c.stored) {
				t.Fatalf("config: %+v", cfg)
			}
		})
	}
}

// A client made for one server address cannot read a login that belongs to another one.
func TestLoginBoundToItsServer(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	_ = st.RefreshStore().Save("fsr_x")
	if _, err := st.UpdateConfig(func(c *state.Config) error { c.Server = "https://foxsync.example.org"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RefreshStoreFor("https://other.example.org").Load(); err == nil {
		t.Fatal("read for another address")
	}
	if got, err := st.RefreshStoreFor("https://foxsync.example.org").Load(); err != nil || got != "fsr_x" {
		t.Fatal(got, err)
	}
}
