package engine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/paths"
	"foxsync/internal/policy"
	"foxsync/internal/state"
)

// policyWithVersion is the embedded policy with another version number and (optionally) a marker retention value.
func policyWithVersion(t *testing.T, v, keepAll int) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(policy.EmbeddedBytes(), &m); err != nil {
		t.Fatal(err)
	}
	m["version"] = v
	m["retention"] = map[string]int{"keep_all_days": keepAll, "keep_daily_days": 365}
	b, _ := json.Marshal(m)
	return b
}

func TestLoadPolicyOnlyTrustsSignedAndNotOlderPolicies(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, evil, _ := ed25519.GenerateKey(rand.Reader)
	orig := policyKey
	policyKey = func() (ed25519.PublicKey, error) { return pub, nil }
	t.Cleanup(func() { policyKey = orig })
	emb := policy.Embedded().Version

	var body []byte
	var sig string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sig != "" {
			w.Header().Set("x-foxsync-policy-sig", sig)
		}
		w.Write(body)
	}))
	defer srv.Close()
	base, _ := api.ParseServer(srv.URL)
	dir := t.TempDir()
	st := &state.State{Env: paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	var errBuf bytes.Buffer
	e := &Engine{St: st, API: api.New(base, nil), Err: &errBuf}
	signed := func(b []byte, k ed25519.PrivateKey) string {
		return base64.StdEncoding.EncodeToString(ed25519.Sign(k, b))
	}
	keepAll := func() int { return e.loadPolicy(context.Background()).Retention.KeepAllDays }

	// 1. unsigned: the embedded policy stays, the reason is logged once
	body, sig = policyWithVersion(t, emb+1, 11), ""
	if got := keepAll(); got != policy.Embedded().Retention.KeepAllDays {
		t.Fatalf("an unsigned policy was used (keep_all_days %d)", got)
	}
	if n := strings.Count(errBuf.String(), "was not used"); n != 1 || !strings.Contains(errBuf.String(), "no policy signature") {
		t.Fatalf("log: %q", errBuf.String())
	}
	keepAll()
	if n := strings.Count(errBuf.String(), "was not used"); n != 1 {
		t.Fatalf("the same reason must be logged once, got %d", n)
	}

	// 2. signed by another key: refused
	body = policyWithVersion(t, emb+1, 12)
	sig = signed(body, evil)
	if keepAll() == 12 {
		t.Fatal("a policy signed by another key was used")
	}

	// 3. properly signed: used and cached with its signature
	body = policyWithVersion(t, emb+2, 13)
	sig = signed(body, priv)
	if keepAll() != 13 {
		t.Fatal("a signed policy was not used")
	}
	if _, err := os.Stat(st.PolicyCache() + ".sig"); err != nil {
		t.Fatal("the signature was not cached")
	}

	// 4. tampered in transit (one byte after signing): the last good cached policy stays
	good := body
	body = policyWithVersion(t, emb+2, 99)
	sig = signed(good, priv)
	if got := keepAll(); got != 13 {
		t.Fatalf("a tampered policy replaced the cached one (%d)", got)
	}

	// 5. a signed but OLDER policy is refused too (replay), the newer cached one stays
	body = policyWithVersion(t, emb+1, 14)
	sig = signed(body, priv)
	if got := keepAll(); got != 13 {
		t.Fatalf("an older signed policy was accepted (%d)", got)
	}

	// 6. server unreachable: the cached signed policy
	srv.Close()
	if got := keepAll(); got != 13 {
		t.Fatalf("offline: %d", got)
	}

	// 7. an old unsigned cache (from 0.10.x) is not trusted
	os.Remove(st.PolicyCache() + ".sig")
	if got := keepAll(); got != policy.Embedded().Retention.KeepAllDays {
		t.Fatalf("an unsigned cache was trusted (%d)", got)
	}
}

// The built-in policy of a newer binary beats an older cached signed policy when the server cannot be reached.
func TestOlderCachedPolicyNeverBeatsTheBuiltInOne(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	orig, origV := policyKey, embeddedVersion
	policyKey = func() (ed25519.PublicKey, error) { return pub, nil }
	t.Cleanup(func() { policyKey, embeddedVersion = orig, origV })
	dir := t.TempDir()
	st := &state.State{Env: paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	body := policyWithVersion(t, 2, 13)
	if err := os.MkdirAll(st.Env.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(st.PolicyCache(), body, 0o600)
	os.WriteFile(st.PolicyCache()+".sig", []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, body))+"\n"), 0o600)
	srv := httptest.NewServer(http.NotFoundHandler())
	base, _ := api.ParseServer(srv.URL)
	srv.Close() // unreachable
	e := &Engine{St: st, API: api.New(base, nil), Err: &bytes.Buffer{}}
	embeddedVersion = func() int { return 2 }
	if got := e.loadPolicy(context.Background()); got.Retention.KeepAllDays != 13 {
		t.Fatalf("a cached policy of the same version as the built-in one is fine (%d)", got.Retention.KeepAllDays)
	}
	embeddedVersion = func() int { return 3 }
	if got := e.loadPolicy(context.Background()); got.Retention.KeepAllDays != policy.Embedded().Retention.KeepAllDays {
		t.Fatalf("an older cached policy beat the built-in one (%d)", got.Retention.KeepAllDays)
	}
	if got := TrustedPolicy(st); got.Retention.KeepAllDays != policy.Embedded().Retention.KeepAllDays {
		t.Fatal("TrustedPolicy used an older cached policy")
	}
	embeddedVersion = func() int { return 2 }
	if got := TrustedPolicy(st); got.Retention.KeepAllDays != 13 {
		t.Fatal("TrustedPolicy ignored the signed cache")
	}
	os.Remove(st.PolicyCache() + ".sig") // an unsigned cache is never trusted
	if got := TrustedPolicy(st); got.Retention.KeepAllDays == 13 {
		t.Fatal("TrustedPolicy trusted an unsigned cache")
	}
}

// Rules another foxsync program on this computer fetched are taken over from disk; an owner's sync asks the server.
func TestNewerRulesAreTakenOverWithoutARestart(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	orig, emb := policyKey, policy.Embedded().Version
	policyKey = func() (ed25519.PublicKey, error) { return pub, nil }
	t.Cleanup(func() { policyKey = orig })
	body := policyWithVersion(t, emb+1, 12)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-foxsync-policy-sig", base64.StdEncoding.EncodeToString(ed25519.Sign(priv, body)))
		w.Write(body)
	}))
	defer srv.Close()
	base, _ := api.ParseServer(srv.URL)
	dir := t.TempDir()
	st := &state.State{Env: paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	open := func() *Engine { return &Engine{St: st, API: api.New(base, nil), Err: &bytes.Buffer{}} }
	service, cli := open(), open()
	service.RefreshPolicy(context.Background())
	if service.AdoptNewerPolicy() || service.Pol.Version != emb+1 {
		t.Fatalf("version %d; the service's own rules counted as newer", service.Pol.Version)
	}
	body = policyWithVersion(t, emb+2, 13)
	cli.RefreshPolicy(context.Background())
	if !service.AdoptNewerPolicy() || service.Pol.Version != emb+2 {
		t.Fatalf("the newer rules were not taken over (version %d)", service.Pol.Version)
	}
	if service.AdoptNewerPolicy() {
		t.Fatal("taken over twice")
	}
	// changed on disk without a valid signature: the rules in use stay
	os.WriteFile(st.PolicyCache(), policyWithVersion(t, emb+9, 14), 0o600)
	later := time.Now().Add(time.Hour)
	os.Chtimes(st.PolicyCache()+".sig", later, later)
	if service.AdoptNewerPolicy() || service.Pol.Version != emb+2 {
		t.Fatalf("unsigned rules were taken over (version %d)", service.Pol.Version)
	}
}
