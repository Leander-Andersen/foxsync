package engine

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// memServer is the smallest in-memory copy of the Worker's snapshot protocol: heads, blobs, commits and snapshot rows.
type memServer struct {
	mu    sync.Mutex
	heads map[string]string // pid/layer -> snapshot id
	snaps map[string]map[string]any
	blobs map[string][]byte
	n     int
	// fail, when set, may answer a request itself (fault injection)
	fail func(w http.ResponseWriter, r *http.Request) bool
	// strict refuses a commit that names a blob the server does not have, like the Worker (422 blob_not_owned)
	strict bool
	// bundles: the server knows many blobs in one request (0.12.0)
	bundles bool
}

// bundle answers the two bundle routes.
func (s *memServer) bundle(w http.ResponseWriter, p string, body []byte) {
	if p == "/api/blobs/get" {
		var in struct{ IDs []string }
		json.Unmarshal(body, &in)
		for _, id := range in.IDs {
			h, _ := hex.DecodeString(id)
			w.Write(h)
			b, ok := s.blobs[id]
			n := uint32(len(b))
			if !ok {
				n = 0xFFFFFFFF
			}
			w.Write(binary.BigEndian.AppendUint32(nil, n))
			w.Write(b)
		}
		return
	}
	type result struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	var out []result
	for len(body) >= 36 {
		id, n := hex.EncodeToString(body[:32]), binary.BigEndian.Uint32(body[32:])
		s.blobs[id] = body[36 : 36+n]
		out, body = append(out, result{id, "stored"}), body[36+n:]
	}
	json.NewEncoder(w).Encode(map[string]any{"results": out})
}

// setFail sets what may answer a request instead of the server; nil ends that.
func (s *memServer) setFail(f func(http.ResponseWriter, *http.Request) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = f
}

func (s *memServer) newID() string {
	s.n++
	const alpha = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	b := []byte("01M000000000000000000000000")[:26]
	for i, n := 25, s.n; n > 0; i, n = i-1, n/32 {
		b[i] = alpha[n%32]
	}
	return string(b)
}

// deviceTokenSuffix is the 43-character token body of a named computer ("A" -> "A000...").
func deviceTokenSuffix(name string) string { return name + strings.Repeat("0", 43-len(name)) }

// deviceOfBearer recovers the computer a request came from ("d" for the anonymous default token).
func deviceOfBearer(h string) string {
	sfx := strings.TrimPrefix(h, "Bearer fsa_")
	if len(sfx) != 43 || strings.Trim(sfx, "A") == "" {
		return "d"
	}
	return strings.TrimRight(sfx, "0")
}

func (s *memServer) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		j := func(code int, v any) {
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(v)
		}
		p := r.URL.Path
		body, _ := io.ReadAll(r.Body)
		if s.fail != nil && s.fail(w, r) {
			return
		}
		switch {
		case p == "/api/profiles":
			j(200, map[string]any{"profiles": []any{map[string]any{"id": "01M99WXRK0000000000000000A", "name": "Work", "heads": map[string]any{}, "key_id": "01M99KEY00000000000000000A", "family": "gecko"}}})
		case p == "/api/profiles/deleted":
			j(200, map[string]any{"profiles": []any{}})
		case p == "/api/token":
			// the access token carries the device: newDevice gives every computer a refresh token made of its name
			var in struct {
				RefreshToken string `json:"refresh_token"`
			}
			_ = json.Unmarshal(body, &in)
			sfx := strings.TrimPrefix(in.RefreshToken, "fsr_")
			if len(sfx) != 43 {
				sfx = strings.Repeat("A", 43)
			}
			j(200, map[string]any{"access_token": "fsa_" + sfx, "expires_in": 900, "refresh_token": "fsr_" + sfx})
		case strings.HasSuffix(p, "/head"):
			parts := strings.Split(p, "/") // "", api, profiles, pid, layers, layer, head
			var h any
			if v := s.heads[parts[3]+"/"+parts[5]]; v != "" {
				h = v
			}
			j(200, map[string]any{"head": h})
		case p == "/api/blobs/check":
			var in struct{ IDs []string }
			json.Unmarshal(body, &in)
			miss := []string{}
			for _, id := range in.IDs {
				if _, ok := s.blobs[id]; !ok {
					miss = append(miss, id)
				}
			}
			j(200, map[string]any{"missing": miss})
		case s.bundles && (p == "/api/blobs/get" || p == "/api/blobs/put"):
			s.bundle(w, p, body)
		case strings.HasPrefix(p, "/api/blobs/") && r.Method == "PUT":
			s.blobs[strings.TrimPrefix(p, "/api/blobs/")] = body
			j(201, map[string]any{})
		case strings.HasPrefix(p, "/api/blobs/"):
			b, ok := s.blobs[strings.TrimPrefix(p, "/api/blobs/")]
			if !ok {
				j(404, map[string]any{"error": "blob_not_found"})
				return
			}
			w.Write(b)
		case strings.HasSuffix(p, "/commits"):
			parts := strings.Split(p, "/")
			k := parts[3] + "/" + parts[5]
			var in api.CommitReq
			json.Unmarshal(body, &in)
			cur := s.heads[k]
			if (in.Base == nil && cur != "") || (in.Base != nil && *in.Base != cur) {
				j(409, map[string]any{"error": "head_moved", "head": cur})
				return
			}
			if s.strict {
				for _, b := range in.Blobs {
					if _, ok := s.blobs[b]; !ok {
						j(422, map[string]any{"error": "blob_not_owned"})
						return
					}
				}
			}
			id := s.newID()
			s.snaps[id] = map[string]any{"id": id, "profile_id": parts[3], "layer": parts[5], "device_id": deviceOfBearer(r.Header.Get("authorization")), "created_at": time.Now().UnixMilli(), "size": in.Size, "manifest_blob": in.ManifestBlob}
			if in.Base != nil { // like the Worker: the history keeps the parent and the merge parent
				s.snaps[id]["parent_id"] = *in.Base
			}
			if in.MergeParent != nil {
				s.snaps[id]["merge_parent_id"] = *in.MergeParent
			}
			s.heads[k] = id
			j(201, map[string]any{"id": id})
		case strings.HasPrefix(p, "/api/snapshots/"):
			sn, ok := s.snaps[strings.TrimPrefix(p, "/api/snapshots/")]
			if !ok {
				j(404, map[string]any{"error": "snapshot_not_found"})
				return
			}
			j(200, sn)
		default:
			t.Errorf("unexpected request %s %s", r.Method, p)
			j(404, map[string]any{"error": "nope"})
		}
	})
}

// device is one computer: its own state dir, profile dir and engine, sharing the account key and the server.
func newDevice(t *testing.T, srv *httptest.Server, keys *crypt.Keys, name string) (*Engine, state.Mapping) {
	dir := t.TempDir()
	st := &state.State{Env: paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	prof := filepath.Join(dir, "p1.Work")
	if err := os.MkdirAll(prof, 0o700); err != nil {
		t.Fatal(err)
	}
	m := state.Mapping{Path: prof, Family: "firefox", LogicalID: "01M99WXRK0000000000000000A", LogicalName: "Work"}
	base, err := api.ParseServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &state.Config{Server: srv.URL, DeviceID: name, Mappings: []state.Mapping{m}}
	ks := newKeyState()
	ks.held["01M99KEY00000000000000000A"] = keys
	e := &Engine{St: st, Cfg: cfg, ks: ks, API: api.New(base, &memRefresh{tok: "fsr_" + deviceTokenSuffix(name)}), Keys: keys,
		Pol: testPolicy(), Merger: &ThreeWay{Attempts: 3, Sleep: func(time.Duration) {}}, Out: io.Discard, Err: &bytes.Buffer{}}
	return e, m
}

func prefsText(t *testing.T, m state.Mapping) string {
	b, err := os.ReadFile(filepath.Join(m.Path, "prefs.js"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writePrefs(t *testing.T, m state.Mapping, lines ...string) {
	var b strings.Builder
	for _, l := range lines {
		fmt.Fprintf(&b, "user_pref(%s);\n", l)
	}
	if err := os.WriteFile(filepath.Join(m.Path, "prefs.js"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The server's retention removed the snapshot a computer last synced from (its browser stayed open, so its base did not
// advance). Every push used to fail forever with "load base ...: 404 snapshot_not_found". Now the push merges this
// computer's and the server's data like a first transfer (both kept, a backup first), and the next round is quiet.
func TestLostBaseKeepsBothAndConverges(t *testing.T) {
	// not parallel: the "lost base" note is logged once per process for a snapshot id, and test ids repeat
	ctx := context.Background()
	mk, _ := crypt.NewMasterKey()
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		t.Fatal(err)
	}
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	srv := httptest.NewServer(ms.handler(t))
	defer srv.Close()

	a, ma := newDevice(t, srv, keys, "A")
	b, mb := newDevice(t, srv, keys, "B")

	// A pushes the first snapshot
	writePrefs(t, ma, `"shared.pref", "1"`)
	if _, err := a.pushStaged(ctx, ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	s1, _ := a.St.Base(ma.Key(), "common")
	if s1 == "" {
		t.Fatal("A has no base after its first push")
	}
	// B gets that state (same base), adds a pref of its own and pushes: head moves to s2
	writePrefs(t, mb, `"shared.pref", "1"`)
	_ = b.St.SetBase(mb.Key(), "common", s1)
	writePrefs(t, mb, `"shared.pref", "1"`, `"b.only", "from-B"`)
	if _, err := b.pushStaged(ctx, mb, nil, nil); err != nil {
		t.Fatal(err)
	}
	s2, _ := b.St.Base(mb.Key(), "common")
	if s2 == "" || s2 == s1 {
		t.Fatalf("B did not advance the head: %q", s2)
	}
	// A (browser open: base stays s1) has a change of its own; retention removes s1 from the server
	writePrefs(t, ma, `"shared.pref", "1"`, `"a.only", "from-A"`)
	ms.mu.Lock()
	delete(ms.snaps, s1)
	ms.mu.Unlock()

	lostBaseSeen.Clear() // logged once per process; the test may run more than once
	res, err := a.pushStaged(ctx, ma, nil, nil)
	if err != nil {
		t.Fatalf("a lost base must not fail the push: %v", err)
	}
	if len(res) == 0 || res[0].Status != StMerged {
		t.Fatalf("want the common layer merged, got %+v", res)
	}
	t.Logf("detail: %q err: %s", res[0].Detail, a.Err.(*bytes.Buffer).String())
	if !strings.Contains(a.Err.(*bytes.Buffer).String(), "no longer on the server") {
		t.Fatalf("the recovery must be logged, got %q", a.Err.(*bytes.Buffer).String())
	}
	// both sides' data survive, locally and on the server
	got := prefsText(t, ma)
	for _, want := range []string{"shared.pref", "a.only", "from-A", "b.only", "from-B"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%s missing after the merge:\n%s", want, got)
		}
	}
	// the normal local backup happened before the profile was written
	if bk, _ := filepath.Glob(filepath.Join(a.St.BackupDir(), "*")); len(bk) == 0 {
		t.Fatal("no local backup was taken before applying the merge")
	}
	// the base advanced to the merged snapshot: the lost one is gone from state
	base, _ := a.St.Base(ma.Key(), "common")
	head := ms.heads[ma.LogicalID+"/common"]
	if base == "" || base == s1 || base != head {
		t.Fatalf("base must be the merged head: base %q head %q lost %q", base, head, s1)
	}
	// the next rounds are quiet: no error, no new commit, no new recovery
	for i := 0; i < 2; i++ {
		if _, err := a.pushStaged(ctx, ma, nil, nil); err != nil {
			t.Fatalf("round %d after the recovery: %v", i+2, err)
		}
		if h := ms.heads[ma.LogicalID+"/common"]; h != head {
			t.Fatalf("round %d committed again: %s -> %s", i+2, head, h)
		}
	}
	// B picks the merge up and ends with the same data; nothing was deleted on either side
	if _, err := b.pushStaged(ctx, mb, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prefsText(t, mb), "from-B") {
		t.Fatal("B lost its own data")
	}
}

// Only a missing BASE snapshot triggers the recovery: any other failure stays a failure.
func TestLostBaseOnlyFor404SnapshotNotFound(t *testing.T) {
	t.Parallel()
	if !IsLostBase(&api.APIError{Status: 404, Code: "snapshot_not_found"}) {
		t.Fatal("404 snapshot_not_found is the lost-base signal")
	}
	for _, e := range []*api.APIError{{Status: 404, Code: "blob_not_found"}, {Status: 500, Code: "snapshot_not_found"}, {Status: 403, Code: "forbidden"}} {
		if IsLostBase(e) {
			t.Fatalf("%+v must not count as a lost base", e)
		}
	}
	if IsLostBase(fmt.Errorf("network down")) {
		t.Fatal("a network error is not a lost base")
	}
}
