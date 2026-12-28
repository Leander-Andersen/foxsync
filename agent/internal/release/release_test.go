package release

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func throwaway(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func TestEmbeddedKeyIsPlaceholderUntilTheOwnerGeneratesOne(t *testing.T) {
	_, err := EmbeddedKey()
	// Once the owner commits a real key this test must keep passing: either state is valid, but
	// a placeholder must be reported as ErrPlaceholderKey, never as a random parse error.
	if err != nil && !errors.Is(err, ErrPlaceholderKey) {
		t.Fatalf("embedded key: %v", err)
	}
	if _, err := ParsePublicKey([]byte("# FOXSYNC-PLACEHOLDER-PUBKEY\n# nothing\n")); !errors.Is(err, ErrPlaceholderKey) {
		t.Fatalf("placeholder: %v", err)
	}
	if _, err := ParsePublicKey([]byte("garbage")); err == nil || errors.Is(err, ErrPlaceholderKey) {
		t.Fatalf("garbage must be an error but not a placeholder: %v", err)
	}
}

func TestParsePublicKeyRoundTrip(t *testing.T) {
	pub, _ := throwaway(t)
	der, _ := x509.MarshalPKIXPublicKey(pub)
	got, err := ParsePublicKey(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	if err != nil || !got.Equal(pub) {
		t.Fatalf("%v", err)
	}
}

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.0.1", "0.0.2", -1}, {"0.0.2", "0.0.1", 1}, {"1.2.3", "1.2.3", 0}, {"0.2.0-dev", "0.2.0", -1},
		{"0.10.0", "0.9.0", 1}, {"1.0.0-rc.2", "1.0.0-rc.10", -1}, {"1.0.0-alpha", "1.0.0-rc", -1},
	} {
		got, err := Compare(c.a, c.b)
		if err != nil || got != c.want {
			t.Errorf("Compare(%s,%s) = %d, %v; want %d", c.a, c.b, got, err, c.want)
		}
	}
	if _, err := Compare("x", "1.0.0"); err == nil {
		t.Error("bad version must fail")
	}
	if !IsDev("0.2.0-dev") || IsDev("0.2.0") || IsDev("0.2.0-rc.1") {
		t.Error("IsDev")
	}
}

type fakeRelease struct {
	priv     ed25519.PrivateKey
	version  string
	binary   []byte
	manifest []byte
	sig      string
	// tamper switches
	badSig, badSHA, badSize bool
	// the latest-manifest signature belongs to another version (the target moved between the two requests)
	latestSig string
}

func (f *fakeRelease) build(file string) {
	sum := sha256.Sum256(f.binary)
	sha := hex.EncodeToString(sum[:])
	size := int64(len(f.binary))
	if f.badSHA {
		sha = strings.Repeat("0", 64)
	}
	if f.badSize {
		size++
	}
	f.manifest, _ = json.Marshal(Manifest{Version: f.version, Files: map[string]FileInfo{file: {SHA256: sha, Size: size}}, PublishedAt: "2026-11-29T00:00:00Z"})
	f.sig = EncodeSignature(ed25519.Sign(f.priv, f.manifest))
	if f.badSig {
		f.manifest = append([]byte(nil), f.manifest...)
		f.manifest[len(f.manifest)-3] ^= 1 // flipped after signing
	}
}

func (f *fakeRelease) serve(file string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/agent/manifest.json":
			w.Write(f.manifest)
		case "/agent/manifest.json.sig":
			if f.latestSig != "" {
				w.Write([]byte(f.latestSig))
				return
			}
			w.Write([]byte(f.sig))
		case "/agent/" + f.version + "/manifest.json.sig":
			w.Write([]byte(f.sig))
		case "/agent/" + f.version + "/" + file:
			w.Write(f.binary)
		default:
			http.NotFound(w, r)
		}
	}))
}

func elf(tag string) []byte { return append([]byte("\x7fELF"), []byte(strings.Repeat(tag, 50))...) }

func setup(t *testing.T, mut func(*fakeRelease), current string) (*Updater, *fakeRelease, string, func()) {
	t.Helper()
	pub, priv := throwaway(t)
	f := &fakeRelease{priv: priv, version: "0.0.2", binary: elf("new")}
	if mut != nil {
		mut(f)
	}
	f.build("foxsync-linux-amd64")
	srv := f.serve("foxsync-linux-amd64")
	dir := t.TempDir()
	exe := filepath.Join(dir, "foxsync")
	if err := os.WriteFile(exe, elf("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Updater{Server: srv.URL, Key: pub, Current: current, File: "foxsync-linux-amd64", Exe: exe}, f, exe, srv.Close
}

func TestUpdateGoodSignature(t *testing.T) {
	u, f, exe, done := setup(t, nil, "0.0.1")
	defer done()
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st, _ := u.Compare(m)
	if !st.Newer || st.Latest != "0.0.2" {
		t.Fatalf("%+v", st)
	}
	res, err := u.Apply(context.Background(), m, false)
	if err != nil || !res.Updated {
		t.Fatalf("%+v %v", res, err)
	}
	got, _ := os.ReadFile(exe)
	if string(got) != string(f.binary) {
		t.Fatal("binary not replaced")
	}
	if fi, _ := os.Stat(exe); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755 { // Windows has no mode bits
		t.Fatalf("mode %v", fi.Mode())
	}
	prev, err := os.ReadFile(exe + ".prev")
	if err != nil || string(prev) != string(elf("old")) {
		t.Fatalf("prev not kept: %v", err)
	}
	// rollback restores the old binary
	if _, err := u.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(elf("old")) {
		t.Fatal("rollback failed")
	}
	if _, err := u.Rollback(); err == nil {
		t.Fatal("second rollback must fail")
	}
	// no stray temp files
	ents, _ := os.ReadDir(filepath.Dir(exe))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".foxsync-update-") {
			t.Fatalf("left over %s", e.Name())
		}
	}
}

func TestUpdateRefusals(t *testing.T) {
	cases := []struct {
		name    string
		mut     func(*fakeRelease)
		current string
		allow   bool
		fetchEr error // expected from Fetch
		applyEr string
	}{
		{"bad signature", func(f *fakeRelease) { f.badSig = true }, "0.0.1", false, ErrBadSignature, ""},
		{"wrong sha", func(f *fakeRelease) { f.badSHA = true }, "0.0.1", false, nil, "sha256"},
		{"wrong size", func(f *fakeRelease) { f.badSize = true }, "0.0.1", false, nil, "size"},
		{"downgrade", nil, "0.0.3", false, nil, ErrDowngrade.Error()},
		{"not ELF", func(f *fakeRelease) { f.binary = []byte("#!/bin/sh\necho pwned\n" + strings.Repeat("x", 40)) }, "0.0.1", false, nil, "ELF"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u, _, exe, done := setup(t, c.mut, c.current)
			defer done()
			m, err := u.Fetch(context.Background())
			if c.fetchEr != nil {
				if !errors.Is(err, c.fetchEr) {
					t.Fatalf("Fetch err = %v, want %v", err, c.fetchEr)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				_, err = u.Apply(context.Background(), m, c.allow)
				if err == nil || !strings.Contains(err.Error(), c.applyEr) {
					t.Fatalf("Apply err = %v, want containing %q", err, c.applyEr)
				}
			}
			if got, _ := os.ReadFile(exe); string(got) != string(elf("old")) {
				t.Fatal("binary was modified despite the refusal")
			}
			if _, err := os.Stat(exe + ".prev"); err == nil {
				t.Fatal(".prev must not exist after a refusal")
			}
		})
	}
}

func TestDowngradeAllowedExplicitly(t *testing.T) {
	u, f, exe, done := setup(t, nil, "0.0.3")
	defer done()
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Apply(context.Background(), m, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(f.binary) {
		t.Fatal("not installed")
	}
}

func TestSignatureFromAnotherKeyIsRefused(t *testing.T) {
	u, _, _, done := setup(t, nil, "0.0.1")
	defer done()
	other, _ := throwaway(t)
	u.Key = other
	if _, err := u.Fetch(context.Background()); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("got %v", err)
	}
}

func TestPlaceholderKeyRefuses(t *testing.T) {
	u, _, exe, done := setup(t, nil, "0.0.1")
	defer done()
	u.Key = nil
	if _, err := EmbeddedKey(); !errors.Is(err, ErrPlaceholderKey) {
		t.Skip("a real key is embedded; the placeholder case is covered by TestEmbeddedKeyIsPlaceholderUntilTheOwnerGeneratesOne")
	}
	if _, err := u.Fetch(context.Background()); !errors.Is(err, ErrPlaceholderKey) {
		t.Fatalf("got %v", err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(elf("old")) {
		t.Fatal("modified")
	}
}

func TestMissingSignatureRefused(t *testing.T) {
	pub, _ := throwaway(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/manifest.json" {
			w.Write([]byte(`{"version":"9.9.9","files":{}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	u := &Updater{Server: srv.URL, Key: pub, Current: "0.0.1"}
	if _, err := u.Fetch(context.Background()); err == nil {
		t.Fatal("an unsigned manifest must be refused")
	}
}

func TestParseManifestRejectsGarbage(t *testing.T) {
	for _, bad := range []string{
		`{}`, `{"version":"1.0","files":{}}`,
		`{"version":"1.0.0","files":{"../x":{"sha256":"` + strings.Repeat("a", 64) + `","size":1}}}`,
		`{"version":"1.0.0","files":{"foxsync-linux-amd64":{"sha256":"zz","size":1}}}`,
		`{"version":"1.0.0","files":{"foxsync-linux-amd64":{"sha256":"` + strings.Repeat("a", 64) + `","size":0}}}`,
	} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if fileFor("arm") != "foxsync-linux-armv7" || fileFor("amd64") != "foxsync-linux-amd64" {
		t.Error("file names")
	}
}

func TestTargetMovedBetweenManifestAndSignature(t *testing.T) {
	u, f, _, done := setup(t, nil, "0.0.1")
	defer done()
	other := append([]byte(nil), f.manifest...)
	other[len(other)-3] ^= 1
	f.latestSig = EncodeSignature(ed25519.Sign(f.priv, other)) // the signature of a different manifest
	m, err := u.Fetch(context.Background())
	if err != nil || m.Version != "0.0.2" {
		t.Fatalf("the per-version signature should verify the manifest: %v", err)
	}
	// a manifest that verifies under neither signature is still refused
	f.sig = f.latestSig
	if _, err := u.Fetch(context.Background()); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("got %v", err)
	}
}

// An antivirus program took foxsync.exe away while foxsyncw.exe went on running: the next version must still go in.
func TestUpdateWhenTheProgramFileIsGone(t *testing.T) {
	u, f, exe, done := setup(t, nil, "0.0.1")
	defer done()
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	res, err := u.Apply(context.Background(), m, false)
	if err != nil || !res.Updated {
		t.Fatalf("%+v %v", res, err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(f.binary) {
		t.Fatal("the new program is not there")
	}
}

// The steps of an update are reported as they end, and a missing program file shows as that.
func TestUpdateStepsAreObserved(t *testing.T) {
	u, _, exe, done := setup(t, nil, "0.0.1")
	defer done()
	var seen []string
	u.Observe = func(step string, _ time.Duration, _ int64, err error) {
		if errors.Is(err, ErrProgramMissing) {
			step += " missing"
		} else if err != nil {
			step += " failed"
		}
		seen = append(seen, step)
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Apply(context.Background(), m, false); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(seen, ", "); got != "check missing, download, place" {
		t.Fatal(got)
	}
}
