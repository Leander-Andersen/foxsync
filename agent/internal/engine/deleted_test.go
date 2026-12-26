package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"foxsync/internal/api"
	"foxsync/internal/paths"
	"foxsync/internal/state"
)

type memRefresh struct {
	mu  sync.Mutex
	tok string
}

func (m *memRefresh) Load() (string, error) { return m.tok, nil }
func (m *memRefresh) Save(t string) error   { m.tok = t; return nil }
func (m *memRefresh) Lock() (func(), error) { m.mu.Lock(); return m.mu.Unlock, nil }
func fakeTok(prefix string) string          { return prefix + strings.Repeat("A", 43) }

// fakeProfilesServer answers /api/profiles with no profiles and /api/profiles/deleted with the given ids.
func fakeProfilesServer(t *testing.T, deleted ...string) *api.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token":
			json.NewEncoder(w).Encode(map[string]any{"access_token": fakeTok("fsa_"), "expires_in": 900, "refresh_token": fakeTok("fsr_")})
		case "/api/profiles":
			w.Write([]byte(`{"profiles":[]}`))
		case "/api/profiles/deleted":
			var ps []map[string]any
			for _, id := range deleted {
				ps = append(ps, map[string]any{"id": id, "name": "gone", "deleted_at": 1})
			}
			json.NewEncoder(w).Encode(map[string]any{"profiles": ps})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	base, err := api.ParseServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return api.New(base, &memRefresh{tok: fakeTok("fsr_")})
}

// A profile created a moment ago is missing from the list the daemon fetched seconds before. It must never be
// taken for deleted (0.9.0 unlinked brand-new profiles this way): only the server's deleted list says "deleted".
func TestNewProfileNotTakenForDeleted(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st := &state.State{Env: paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	prof := filepath.Join(dir, "p1")
	if err := os.MkdirAll(prof, 0o700); err != nil {
		t.Fatal(err)
	}
	m := state.Mapping{Path: prof, Family: "firefox", LogicalID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", LogicalName: "new"}
	cfg := &state.Config{Server: "http://127.0.0.1:1", DeviceID: "d", Mappings: []state.Mapping{m}}
	e := &Engine{St: st, Cfg: cfg, ks: newKeyState(), API: fakeProfilesServer(t)}
	err := e.CheckKey(context.Background(), m.LogicalID)
	if _, ok := IsDeleted(err); ok {
		t.Fatalf("a profile the server does not list as deleted must not be deleted: %v", err)
	}
	if len(e.Cfg.Mappings) != 1 || len(st.Notices()) != 0 {
		t.Fatalf("nothing may be unlinked or noted: %+v %+v", e.Cfg.Mappings, st.Notices())
	}
}

// A mapping whose logical profile was deleted on the server is reported (not an abort), unlinked on the spot,
// and recorded as a notice; the local profile folder stays untouched.
func TestDeletedLogicalProfile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st := &state.State{Env: paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	prof := filepath.Join(dir, "p1")
	if err := os.MkdirAll(prof, 0o700); err != nil {
		t.Fatal(err)
	}
	m := state.Mapping{Path: prof, Family: "firefox", LogicalID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", LogicalName: "gone"}
	cfg := &state.Config{Server: "http://127.0.0.1:1", DeviceID: "d", Mappings: []state.Mapping{m}}
	e := &Engine{St: st, Cfg: cfg, ks: newKeyState(), API: fakeProfilesServer(t, m.LogicalID)} // the server lists it as deleted

	err := e.CheckKey(context.Background(), m.LogicalID)
	if _, ok := IsDeleted(err); !ok {
		t.Fatalf("want DeletedError, got %v", err)
	}
	if len(e.Cfg.Mappings) != 0 {
		t.Fatalf("the mapping must be unlinked: %+v", e.Cfg.Mappings)
	}
	re, _ := st.LoadConfig()
	if len(re.Mappings) != 0 {
		t.Fatal("unlink not persisted")
	}
	if _, err := os.Stat(prof); err != nil {
		t.Fatal("the local profile folder must be untouched")
	}
	ns := st.Notices()
	if len(ns) != 1 || ns[0].LogicalName != "gone" || ns[0].Path != prof || ns[0].Family != "firefox" {
		t.Fatalf("notice: %+v", ns)
	}
	// noticing again (another command) does not duplicate it
	_ = e.CheckKey(context.Background(), m.LogicalID)
	if len(st.Notices()) != 1 {
		t.Fatal("duplicate notice")
	}
	ps, err := e.StatusProfile(context.Background(), m, false)
	if err != nil || !ps.Deleted {
		t.Fatalf("status: %+v %v", ps, err)
	}
	if _, err := e.Unlink("nonexistent"); err == nil {
		t.Fatal("unlink of an unlinked profile must fail")
	}
	// "Keep as a normal profile" closes the notice
	if err := e.DismissNotice(ns[0].ID); err != nil || len(st.Notices()) != 0 {
		t.Fatalf("dismiss: %v %+v", err, st.Notices())
	}
	if err := e.DismissNotice(ns[0].ID); err == nil {
		t.Fatal("dismissing twice must fail")
	}
}
