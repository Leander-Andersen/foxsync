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
