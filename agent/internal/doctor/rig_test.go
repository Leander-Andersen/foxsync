package doctor

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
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

	"filippo.io/age"

	"foxsync/internal/crypt"
	"foxsync/internal/engine"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

func ulid(n int) string { return fmt.Sprintf("01M%023d", n) }

const (
	tokTail = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" // 43 characters
)

// rig is one fake computer plus a fake server. The server records every request, so a test can say what was sent.
type rig struct {
	t      *testing.T
	dir    string
	home   string
	st     *state.State
	srv    *httptest.Server
	mk     crypt.MasterKey
	keys   *crypt.Keys
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	env    *Env
	pid    string // the synced profile "Work"
	keyID  string
	rotate bool // the server rotates the refresh token on every exchange

	mu       sync.Mutex
	reqs     []string // "METHOD path"
	profiles []map[string]any
	heads    map[string]string // layer -> snapshot id of profile pid
	snaps    map[string]map[string]any
	blobs    map[string][]byte
	listing  []map[string]any // what the snapshot list of a layer answers (newest first)
	manifest []byte           // release manifest served, nil = 404
	locks    map[string]platform.LockState
	paths    []Binary
	browsers map[string]bool
	inUse    map[string]bool
	nrot     int
	// intercept answers a request itself (true) instead of the fake server; dateSkew moves the server's clock
	intercept func(w http.ResponseWriter, q *http.Request) bool
	dateSkew  time.Duration
	// history is the commits the server took, per profile/layer, newest first
	history map[string][]map[string]any
	ncommit int
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	r := &rig{t: t, dir: dir, home: filepath.Join(dir, "home"), pid: ulid(1), keyID: ulid(2),
		heads: map[string]string{}, history: map[string][]map[string]any{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{},
		locks: map[string]platform.LockState{"daemon.lock": platform.LockHeld, "tray.lock": platform.LockFree}, inUse: map[string]bool{}}
	r.st = &state.State{Env: paths.Env{Home: r.home, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	for _, d := range []string{r.home, r.st.Env.ConfigDir, r.st.Env.DataDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	if r.mk, err = crypt.NewMasterKey(); err != nil {
		t.Fatal(err)
	}
	if r.keys, err = crypt.DeriveKeys(r.mk); err != nil {
		t.Fatal(err)
	}
	r.pub, r.priv, _ = ed25519.GenerateKey(rand.Reader)
	r.profiles = []map[string]any{{"id": r.pid, "name": "Work", "key_id": r.keyID, "family": "gecko", "heads": map[string]any{}}}
	r.srv = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.srv.Close)
	r.browsers = map[string]bool{"firefox": true}
	r.env = &Env{St: r.st, Version: "0.11.0-test", GOOS: "linux", GOARCH: "amd64", Exe: "/usr/bin/foxsync", Now: time.Now,
		CallTimeout: 5 * time.Second, LoginLockWait: 300 * time.Millisecond,
		PathBinaries: func() []Binary { return r.paths },
		Installed:    func() map[string]bool { return r.browsers },
		InUse:        func(dir string) (bool, string) { return r.inUse[dir], "" },
		ProbeLock:    func(name string) platform.LockState { return r.locks[name] },
		Autostart:    func() (string, string) { return "systemd", "" },
		LockHolder:   func(string) (string, bool) { return "/usr/bin/foxsync", true },
		VersionOf:    func(string) string { return "" },
		BootTime:     func() time.Time { return time.Time{} },
		SaveRetry:    100 * time.Millisecond,
		RetryPause:   10 * time.Millisecond,
		OptedOut:     func() bool { return false },
		ReleaseKey:   func() (ed25519.PublicKey, error) { return r.pub, nil },
	}
	r.paths = []Binary{{Path: "/usr/bin/foxsync", Real: "/usr/bin/foxsync", Version: "0.11.0-test"}}
	return r
}

func (r *rig) writes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var w []string
	for _, q := range r.reqs {
		if !strings.HasPrefix(q, "GET ") && q != "POST /api/token" {
			w = append(w, q)
		}
	}
	return w
}

func (r *rig) serve(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, q.Method+" "+q.URL.Path)
	w.Header().Set("date", time.Now().Add(r.dateSkew).UTC().Format(http.TimeFormat))
	if r.intercept != nil && r.intercept(w, q) {
		return
	}
	j := func(code int, v any) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	p := q.URL.Path
	switch {
	case p == "/policy":
		body := policy.EmbeddedBytes()
		w.Header().Set("x-foxsync-policy-sig", base64.StdEncoding.EncodeToString(ed25519.Sign(r.priv, body)))
		_, _ = w.Write(body)
	case p == "/agent/manifest.json" && r.manifest != nil:
		_, _ = w.Write(r.manifest)
	case p == "/agent/manifest.json.sig" && r.manifest != nil:
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(ed25519.Sign(r.priv, r.manifest))))
	case strings.HasPrefix(p, "/agent/"):
		j(404, map[string]any{"error": "not_found"})
	case p == "/api/token":
		var in struct {
			RefreshToken string `json:"refresh_token"`
		}
		_ = json.NewDecoder(q.Body).Decode(&in)
		out := in.RefreshToken
		if r.rotate {
			r.nrot++
			out = fmt.Sprintf("fsr_%043d", r.nrot)
		}
		j(200, map[string]any{"access_token": "fsa_" + tokTail, "expires_in": 900, "refresh_token": out})
	case p == "/api/me":
		j(200, map[string]any{"device": map[string]any{"id": ulid(9), "name": "DESKTOP"},
			"account": map[string]any{"id": ulid(8), "name": "Home", "has_key": true, "key_ids": []string{r.keyID}, "primary_key_id": r.keyID}, "keys": []any{}})
	case p == "/api/blobs/check":
		var in struct {
			IDs []string `json:"ids"`
		}
		_ = json.NewDecoder(q.Body).Decode(&in)
		missing := []string{}
		for _, id := range in.IDs {
			if _, ok := r.blobs[id]; !ok {
				missing = append(missing, id)
			}
		}
		j(200, map[string]any{"missing": missing})
	case strings.HasPrefix(p, "/api/blobs/") && q.Method == "PUT":
		b, _ := io.ReadAll(q.Body)
		r.blobs[strings.TrimPrefix(p, "/api/blobs/")] = b
		j(201, map[string]any{})
	case strings.HasSuffix(p, "/commits"):
		var in struct {
			Base         *string `json:"base"`
			ManifestBlob string  `json:"manifest_blob"`
			Size         int64   `json:"size"`
		}
		_ = json.NewDecoder(q.Body).Decode(&in)
		part := strings.Split(p, "/") // /api/profiles/{pid}/layers/{layer}/commits
		pid, layer := part[3], part[5]
		head := ""
		if h := r.history[pid+"/"+layer]; len(h) > 0 {
			head = h[0]["id"].(string)
		}
		if in.Base != nil && *in.Base != head || in.Base == nil && head != "" {
			j(409, map[string]any{"error": "conflict", "head": head})
			return
		}
		r.ncommit++
		id := ulid(1000 + r.ncommit)
		sn := map[string]any{"id": id, "profile_id": pid, "layer": layer, "parent_id": in.Base, "device_id": ulid(9),
			"created_at": time.Now().UnixMilli(), "size": in.Size, "manifest_blob": in.ManifestBlob}
		r.snaps[id] = sn
		r.history[pid+"/"+layer] = append([]map[string]any{sn}, r.history[pid+"/"+layer]...)
		r.setHead(pid, layer, id)
		j(201, map[string]any{"id": id})
	case strings.HasSuffix(p, "/head"):
		part := strings.Split(p, "/")
		var head any
		if h := r.history[part[3]+"/"+part[5]]; len(h) > 0 {
			head = h[0]["id"]
		}
		j(200, map[string]any{"head": head})
	case p == "/api/devices/me/variants", p == "/api/bases":
		j(200, map[string]any{})
	case p == "/api/profiles":
		j(200, map[string]any{"profiles": r.profiles})
	case strings.HasPrefix(p, "/api/profiles/") && strings.HasSuffix(p, "/snapshots"):
		if r.listing == nil {
			part := strings.Split(p, "/")
			j(200, map[string]any{"snapshots": append([]map[string]any{}, r.history[part[3]+"/"+part[5]]...)})
			return
		}
		j(200, map[string]any{"snapshots": r.listing})
	case strings.HasPrefix(p, "/api/snapshots/"):
		sn, ok := r.snaps[strings.TrimPrefix(p, "/api/snapshots/")]
		if !ok {
			j(404, map[string]any{"error": "snapshot_not_found"})
			return
		}
		j(200, sn)
	case strings.HasPrefix(p, "/api/blobs/"):
		b, ok := r.blobs[strings.TrimPrefix(p, "/api/blobs/")]
		if !ok {
			j(404, map[string]any{"error": "blob_not_found"})
			return
		}
		_, _ = w.Write(b)
	default:
		j(404, map[string]any{"error": "not_found"})
	}
}

// setHead records a layer's head in the profile list. r.mu is held.
func (r *rig) setHead(pid, layer, id string) {
	if pid == r.pid {
		r.heads[layer] = id
	}
	for _, p := range r.profiles {
		if p["id"] == pid {
			heads, _ := p["heads"].(map[string]any)
			next := map[string]any{layer: id}
			for l, h := range heads {
				if l != layer {
					next[l] = h
				}
			}
			p["heads"] = next
		}
	}
}

// publish makes a head for layer of the profile: a manifest with the given conflicts, sealed like a real one.
func (r *rig) publish(layer string, n int, open, decided []snapshot.ConflictEntry) string {
	r.t.Helper()
	man := &snapshot.Manifest{Layer: layer, Files: map[string]snapshot.FileEntry{}, Conflicts: open, Decided: decided,
		Prefs: map[string]any{"browser.startup.homepage": "https://private.example/SECRET-PREF-VALUE"}}
	man.Stamp(r.pid, layer, "", nil, 0, time.Now().Unix())
	raw, err := man.Marshal()
	if err != nil {
		r.t.Fatal(err)
	}
	blob := r.keys.BlobID(raw)
	ct, err := r.keys.SealBlob(raw)
	if err != nil {
		r.t.Fatal(err)
	}
	sid := ulid(100 + n)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.blobs[blob] = ct
	r.snaps[sid] = map[string]any{"id": sid, "profile_id": r.pid, "layer": layer, "device_id": ulid(9), "created_at": 1, "size": 1, "manifest_blob": blob}
	r.heads[layer] = sid
	heads := map[string]any{}
	for l, h := range r.heads {
		heads[l] = h
	}
	r.profiles[0]["heads"] = heads
	return sid
}

// computer writes the settings of an enrolled computer with the given linked profiles (Firefox unless family is set).
func (r *rig) computer(maps ...state.Mapping) {
	r.t.Helper()
	cfg := &state.Config{Server: r.srv.URL, DeviceID: ulid(9), DeviceName: "DESKTOP", Mappings: maps}
	b, _ := json.Marshal(cfg)
	write(r.t, filepath.Join(r.st.Env.ConfigDir, "config.json"), string(b))
	write(r.t, filepath.Join(r.st.Env.DataDir, "refresh_token"), "fsr_"+strings.Repeat("0", 43)+"\n")
	id, err := age.GenerateX25519Identity()
	if err != nil {
		r.t.Fatal(err)
	}
	write(r.t, filepath.Join(r.st.Env.DataDir, "device.key"), id.String()+"\n")
	write(r.t, filepath.Join(r.st.Env.DataDir, "daemon.log"), logLineAt(time.Now().Add(-time.Minute), "info", "daemon started"))
	write(r.t, filepath.Join(r.st.Env.DataDir, "refresh.lock"), "")
	ring := fmt.Sprintf(`{"keys":[{"key_id":%q,"key":%q}]}`, r.keyID, crypt.EncodeRecovery(r.mk))
	write(r.t, filepath.Join(r.st.Env.DataDir, "keyring.json"), ring)
	_ = r.st.SetTime("sync", "device", time.Now().UnixMilli())
}

func (r *rig) mapping(browser, folder string) state.Mapping {
	r.t.Helper()
	p := filepath.Join(r.home, "profiles", browser, folder)
	if err := os.MkdirAll(p, 0o700); err != nil {
		r.t.Fatal(err)
	}
	write(r.t, filepath.Join(p, "prefs.js"), "user_pref(\"browser.startup.homepage\", \"https://private.example/SECRET-PREF-VALUE\");\n")
	return state.Mapping{Path: p, Family: browser, LogicalID: r.pid, LogicalName: "Work"}
}

// healthy: Work linked in Firefox, really uploaded, nothing in conflict.
func (r *rig) healthy() state.Mapping {
	r.t.Helper()
	m := r.mapping("firefox", "abc.work")
	r.computer(m)
	r.sync(m)
	r.mu.Lock()
	r.reqs = nil // what the setup sent is not doctor's
	r.mu.Unlock()
	return m
}

// engine is foxsync itself on this computer, as the command line and the background sync open it.
func (r *rig) engine() *engine.Engine {
	r.t.Helper()
	e, err := engine.Open(testCtx(), r.st, io.Discard, io.Discard)
	if err != nil {
		r.t.Fatal(err)
	}
	return e
}

// sync is one real sync of the copy: upload, download, apply when the browser is closed.
func (r *rig) sync(m state.Mapping) engine.SyncOutcome {
	r.t.Helper()
	o := r.engine().SyncProfile(testCtx(), m)
	if o.Err != nil || o.Conflict != nil {
		r.t.Fatalf("sync: %v %v", o.Err, o.Conflict)
	}
	return o
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) run(opts ...Options) *Report {
	r.t.Helper()
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	return Run(testCtx(), r.env, o)
}

// find returns the results with this id.
func find(rep *Report, id string) []*Result {
	var out []*Result
	for _, x := range rep.Results {
		if x.ID == id {
			out = append(out, x)
		}
	}
	return out
}

// one returns the only result with this id.
func (r *rig) one(rep *Report, id string) *Result {
	r.t.Helper()
	got := find(rep, id)
	if len(got) != 1 {
		r.t.Fatalf("want exactly one %s, got %d\n%s", id, len(got), dump(rep))
	}
	return got[0]
}

func dump(rep *Report) string {
	var b strings.Builder
	Render(&b, rep)
	return b.String()
}

func (r *rig) want(rep *Report, id string, st Status) *Result {
	r.t.Helper()
	x := r.one(rep, id)
	if x.Status != st {
		r.t.Fatalf("%s: want %s, got %s: %s\n%s", id, st, x.Status, x.Message, dump(rep))
	}
	return x
}

// logLineAt is one line as the background sync writes it.
func logLineAt(at time.Time, level, msg string, kv ...string) string {
	l := fmt.Sprintf("ts=%s level=%s msg=%q", at.UTC().Format(time.RFC3339), level, msg)
	for i := 0; i+1 < len(kv); i += 2 {
		l += fmt.Sprintf(" %s=%q", kv[i], kv[i+1])
	}
	return l + "\n"
}

// list is the server's history of a layer, newest first, all made at the same time.
func (r *rig) list(at time.Time, ids ...string) {
	r.listing = nil
	for _, id := range ids {
		r.listing = append(r.listing, map[string]any{"id": id, "profile_id": r.pid, "layer": "common", "manifest_blob": strings.Repeat("a", 64), "created_at": at.UnixMilli()})
	}
}

// log replaces the background sync's log.
func (r *rig) log(lines ...string) {
	write(r.t, filepath.Join(r.st.Env.DataDir, "daemon.log"), strings.Join(lines, ""))
}

// publishFor is publish for another profile of the account; the caller puts the head into the profile list.
func (r *rig) publishFor(pid, layer string, n int, open []snapshot.ConflictEntry) string {
	r.t.Helper()
	man := &snapshot.Manifest{Layer: layer, Files: map[string]snapshot.FileEntry{}, Conflicts: open, Prefs: map[string]any{}}
	man.Stamp(pid, layer, "", nil, 0, time.Now().Unix())
	raw, err := man.Marshal()
	if err != nil {
		r.t.Fatal(err)
	}
	blob := r.keys.BlobID(raw)
	ct, err := r.keys.SealBlob(raw)
	if err != nil {
		r.t.Fatal(err)
	}
	sid := ulid(n)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.blobs[blob] = ct
	r.snaps[sid] = map[string]any{"id": sid, "profile_id": pid, "layer": layer, "device_id": ulid(9), "created_at": 1, "size": 1, "manifest_blob": blob}
	return sid
}
