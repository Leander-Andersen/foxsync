package release

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/api"
)

func TestDecide(t *testing.T) {
	for _, c := range []struct {
		name, cur, target string
		rollback          bool
		floor             string
		want              Action
	}{
		{"same", "0.11.0", "0.11.0", false, "", ActUpToDate},
		{"newer plain", "0.10.9", "0.11.0", false, "", ActUpdate},
		{"newer build", "0.10.9", "0.11.0-b.1", false, "", ActUpdate},
		{"build to build", "0.11.0-b.1", "0.11.0-b.2", false, "", ActUpdate},
		{"build to its release", "0.11.0-b.4", "0.11.0", false, "", ActUpdate},
		{"lowered target: stay", "0.11.0", "0.10.9", false, "", ActStayOlder},
		{"lowered to a build: stay", "0.11.0", "0.11.0-b.3", false, "", ActStayOlder},
		{"rollback above the floor", "0.11.0", "0.10.9", true, "0.10.9", ActRollback},
		{"rollback below the floor", "0.11.0", "0.10.8", true, "0.10.9", ActRefused},
		{"rollback without a floor yet", "0.11.0", "0.9.0", true, "", ActRollback},
		{"rollback flag but target is newer", "0.10.9", "0.11.0", true, "", ActUpdate},
		{"newer but below the floor", "0.1.0", "0.2.0", false, "0.5.0", ActRefused},
		{"floor equals target", "0.11.0", "0.10.9", true, "0.10.9", ActRollback},
	} {
		got, err := Decide(c.cur, c.target, c.rollback, c.floor)
		if err != nil || got != c.want {
			t.Errorf("%s: Decide(%s,%s,rollback=%v,floor=%s) = %s, %v; want %s", c.name, c.cur, c.target, c.rollback, c.floor, got, err, c.want)
		}
	}
	if _, err := Decide("x", "0.1.0", false, ""); err == nil {
		t.Error("a bad version must fail")
	}
}

func TestMaxVersion(t *testing.T) {
	for _, c := range [][3]string{{"", "0.1.0", "0.1.0"}, {"0.1.0", "", "0.1.0"}, {"0.10.9", "0.9.0", "0.10.9"}, {"0.9.0", "0.10.0", "0.10.0"}, {"0.11.0-b.1", "0.11.0", "0.11.0"}} {
		if got := MaxVersion(c[0], c[1]); got != c[2] {
			t.Errorf("MaxVersion(%q,%q) = %q; want %q", c[0], c[1], got, c[2])
		}
	}
}

// targetServer serves a signed manifest for one version and the announced target headers.
type targetServer struct {
	priv       ed25519.PrivateKey
	version    string
	min        string
	announce   string // x-foxsync-target ("" = send none: an old server)
	rollback   bool
	locked     bool
	channels   []string // x-foxsync-channel of every request
	binary     []byte
	manifest   []byte
	sig        string
	downloaded int
}

func (s *targetServer) build() {
	sum := sha256.Sum256(s.binary)
	m := Manifest{Version: s.version, MinVersion: s.min, Files: map[string]FileInfo{"foxsync-linux-amd64": {SHA256: hex.EncodeToString(sum[:]), Size: int64(len(s.binary))}}}
	s.manifest, _ = json.Marshal(m)
	s.sig = EncodeSignature(ed25519.Sign(s.priv, s.manifest))
}

func (s *targetServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.channels = append(s.channels, r.Header.Get("x-foxsync-channel"))
		if s.announce != "" {
			w.Header().Set("x-foxsync-target", s.announce)
			if s.locked {
				w.Header().Set("x-foxsync-locked", "1")
			}
			if s.rollback {
				w.Header().Set("x-foxsync-rollback", "1")
			}
		}
		switch r.URL.Path {
		case "/agent/manifest.json":
			w.Write(s.manifest)
		case "/agent/manifest.json.sig":
			w.Write([]byte(s.sig))
		case "/agent/" + s.version + "/foxsync-linux-amd64":
			s.downloaded++
			w.Write(s.binary)
		default:
			http.NotFound(w, r)
		}
	})
}

type floorBox struct{ v string }

func (f *floorBox) get() string { return f.v }
func (f *floorBox) raise(v string) {
	f.v = MaxVersion(f.v, v)
}

func newTargetUpdater(t *testing.T, s *targetServer, current string, fb *floorBox) (*Updater, string) {
	t.Helper()
	pub, priv := throwaway(t)
	s.priv = priv
	s.binary = elf("target")
	s.build()
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	exe := filepath.Join(t.TempDir(), "foxsync")
	if err := os.WriteFile(exe, elf("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Updater{Server: srv.URL, Key: pub, Current: current, File: "foxsync-linux-amd64", Exe: exe, Floor: fb.get, RaiseFloor: fb.raise}, exe
}

func TestAssessAndInstallTheAnnouncedTarget(t *testing.T) {
	fb := &floorBox{}
	s := &targetServer{version: "0.11.0-b.2", announce: "0.11.0-b.2", min: "0.10.9"}
	u, exe := newTargetUpdater(t, s, "0.10.9", fb)
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a, err := u.Assess(m)
	if err != nil || a.Action != ActUpdate || a.Target != "0.11.0-b.2" || !a.Installs() {
		t.Fatalf("%+v %v", a, err)
	}
	if fb.v != "0.10.9" {
		t.Fatalf("the floor was not remembered from the manifest: %q", fb.v)
	}
	if _, err := u.Apply(context.Background(), m, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(s.binary) {
		t.Fatal("the target was not installed")
	}
}

func TestManifestThatIsNotTheAnnouncedTargetIsRefused(t *testing.T) {
	s := &targetServer{version: "0.12.0", announce: "0.11.0"} // a newer signed release than the one the server wants
	u, _ := newTargetUpdater(t, s, "0.10.9", &floorBox{})
	if _, err := u.Fetch(context.Background()); !errors.Is(err, ErrTargetMismatch) {
		t.Fatalf("got %v", err)
	}
}

func TestOldServerWithoutAnnouncementStillWorks(t *testing.T) {
	s := &targetServer{version: "0.11.0"}
	u, _ := newTargetUpdater(t, s, "0.10.9", &floorBox{})
	m, err := u.Fetch(context.Background())
	if err != nil || u.Target != nil {
		t.Fatalf("%v %v", err, u.Target)
	}
	if a, _ := u.Assess(m); a.Action != ActUpdate {
		t.Fatalf("%+v", a)
	}
}

func TestLoweredTargetStaysAndNeverDowngradesByItself(t *testing.T) {
	s := &targetServer{version: "0.10.9", announce: "0.10.9"}
	u, exe := newTargetUpdater(t, s, "0.11.0", &floorBox{})
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a, _ := u.Assess(m)
	if a.Action != ActStayOlder || a.Installs() {
		t.Fatalf("%+v", a)
	}
	if _, err := u.Apply(context.Background(), m, false); !errors.Is(err, ErrDowngrade) {
		t.Fatalf("Apply must refuse a downgrade: %v", err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(elf("old")) || s.downloaded != 0 {
		t.Fatal("the binary changed or was downloaded")
	}
}

func TestExplicitRollbackAboveTheFloorInstalls(t *testing.T) {
	s := &targetServer{version: "0.10.9", announce: "0.10.9", rollback: true}
	fb := &floorBox{v: "0.10.9"}
	u, exe := newTargetUpdater(t, s, "0.11.0", fb)
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a, _ := u.Assess(m)
	if a.Action != ActRollback || !a.Rollback {
		t.Fatalf("%+v", a)
	}
	if _, err := u.Apply(context.Background(), m, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(s.binary) {
		t.Fatal("not rolled back")
	}
}

func TestRollbackBelowTheFloorIsRefusedEverywhere(t *testing.T) {
	s := &targetServer{version: "0.10.8", announce: "0.10.8", rollback: true}
	fb := &floorBox{v: "0.10.9"}
	u, exe := newTargetUpdater(t, s, "0.11.0", fb)
	_, err := u.Fetch(context.Background())
	if !errors.Is(err, ErrBelowFloor) {
		t.Fatalf("Fetch must refuse a manifest below the floor: %v", err)
	}
	// even handed the manifest directly, Apply (the manual --allow-downgrade path too) refuses
	var m Manifest
	if err := json.Unmarshal(s.manifest, &m); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Apply(context.Background(), &m, true); !errors.Is(err, ErrBelowFloor) {
		t.Fatalf("Apply: %v", err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(elf("old")) || s.downloaded != 0 {
		t.Fatal("the binary changed or was downloaded")
	}
}

func TestFloorOnlyGoesUp(t *testing.T) {
	fb := &floorBox{}
	s := &targetServer{version: "0.11.1", announce: "0.11.1", min: "0.11.0"}
	u, _ := newTargetUpdater(t, s, "0.11.0", fb)
	if _, err := u.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fb.v != "0.11.0" {
		t.Fatalf("floor %q", fb.v)
	}
	s.version, s.announce, s.min = "0.11.0", "0.11.0", "0.9.0" // a manifest with a lower floor never lowers it
	s.build()
	if _, err := u.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fb.v != "0.11.0" {
		t.Fatalf("floor went down: %q", fb.v)
	}
}

func TestFetchRecordsTheAnnouncedTargetForTheDaemon(t *testing.T) {
	api.ResetSeenTarget()
	s := &targetServer{version: "0.11.0-b.1", announce: "0.11.0-b.1", rollback: true}
	u, _ := newTargetUpdater(t, s, "0.10.9", &floorBox{})
	if _, err := u.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := api.SeenTarget(); st == nil || st.Version != "0.11.0-b.1" || !st.Rollback {
		t.Fatalf("%+v", st)
	}
}

func TestManifestRequestsEchoTheAnnouncedChannel(t *testing.T) {
	api.ResetSeenTarget()
	defer api.ResetSeenTarget()
	s := &targetServer{version: "0.11.0-b.2", announce: "0.11.0-b.2"}
	u, _ := newTargetUpdater(t, s, "0.10.9", &floorBox{})
	// nothing announced yet (a fresh computer, an old server): no header, the server picks its own channel
	if _, err := u.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range s.channels {
		if c != "" {
			t.Fatalf("a manifest request carried channel %q before any announcement", c)
		}
	}
	// a device answer announced beta: the manifest fetch echoes it
	api.SetSeenChannel("beta", "server")
	s.channels = nil
	if _, err := u.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(s.channels) != 2 { // manifest and signature
		t.Fatalf("requests: %v", s.channels)
	}
	for _, c := range s.channels {
		if c != "beta" {
			t.Fatalf("a manifest request carried channel %q", c)
		}
	}
	api.SetSeenChannel("main", "server")
	s.channels = nil
	if _, err := u.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.channels[0] != "main" {
		t.Fatalf("after the server moved to main: %v", s.channels)
	}
}

func TestAssessmentKnowsAboutTheLock(t *testing.T) {
	s := &targetServer{version: "0.11.0-b.2", announce: "0.11.0-b.2", locked: true}
	u, _ := newTargetUpdater(t, s, "0.10.9", &floorBox{})
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := u.Assess(m); !a.Locked {
		t.Fatalf("%+v", a)
	}
	s.locked = false
	m, _ = u.Fetch(context.Background())
	if a, _ := u.Assess(m); a.Locked {
		t.Fatalf("%+v", a)
	}
}

// Switching beta -> main while running a newer test build must not downgrade: the computer stays until main passes it.
func TestSwitchingFromBetaToMainStaysOnTheNewerBuildUntilMainPassesIt(t *testing.T) {
	// main is 0.10.9 while this computer runs 0.11.0-b.2
	s := &targetServer{version: "0.10.9", announce: "0.10.9"}
	u, exe := newTargetUpdater(t, s, "0.11.0-b.2", &floorBox{})
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a, _ := u.Assess(m)
	if a.Action != ActStayOlder || a.Installs() {
		t.Fatalf("%+v", a)
	}
	if _, err := u.Apply(context.Background(), m, false); !errors.Is(err, ErrDowngrade) {
		t.Fatalf("Apply must refuse: %v", err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(elf("old")) || s.downloaded != 0 {
		t.Fatal("the binary changed")
	}
	// main becomes 0.11.0, which sorts above every 0.11.0-b.N: now it installs
	s2 := &targetServer{version: "0.11.0", announce: "0.11.0"}
	u2, _ := newTargetUpdater(t, s2, "0.11.0-b.2", &floorBox{})
	m2, err := u2.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a2, _ := u2.Assess(m2); a2.Action != ActUpdate {
		t.Fatalf("%+v", a2)
	}
}
