package setup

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
	"slices"
	"strings"
	"syscall"
	"testing"

	"foxsync/internal/release"
)

func options(t *testing.T) (Options, *[]string, *int) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(nil)
	files := map[string][]byte{release.WindowsFile: []byte("MZ console"), release.WindowsGUIFile: []byte("MZ window")}
	m := release.Manifest{Version: "1.2.3", Files: map[string]release.FileInfo{}}
	for n, b := range files {
		sum := sha256.Sum256(b)
		m.Files[n] = release.FileInfo{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))}
	}
	man, _ := json.Marshal(m)
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch name := strings.TrimPrefix(r.URL.Path, "/agent/"); name {
		case "manifest.json":
			w.Write(man)
		case "manifest.json.sig":
			w.Write([]byte(release.EncodeSignature(ed25519.Sign(priv, man))))
		default:
			w.Write(files[strings.TrimPrefix(name, "1.2.3/")])
		}
	}))
	t.Cleanup(srv.Close)
	var ran []string
	return Options{
		Dir: filepath.Join(t.TempDir(), "foxsync"), Server: srv.URL,
		Updater:  &release.Updater{Server: srv.URL, Key: pub, File: release.WindowsFile},
		Register: func(string) error { ran = append(ran, "register"); return nil },
		Run: func(_ context.Context, exe string, args ...string) error {
			ran = append(ran, strings.Join(args, " "))
			return nil
		},
		Log: func(string) {},
	}, &ran, &requests
}

func TestInstallSteps(t *testing.T) {
	o, ran, _ := options(t)
	r, err := Install(context.Background(), o)
	if err != nil || !r.Changed || r.Version != "1.2.3" || r.Exe != filepath.Join(o.Dir, "foxsync.exe") {
		t.Fatalf("%+v %v", r, err)
	}
	if want := []string{"version", "register", "install-service", "install-desktop"}; !slices.Equal(*ran, want) {
		t.Fatalf("steps %q", *ran)
	}
	// a repair does the same again
	o.Connected = o.Server
	*ran = nil
	if r, err = Install(context.Background(), o); err != nil || r.Changed || len(*ran) != 4 {
		t.Fatalf("repair: %+v %v %q", r, err, *ran)
	}
}

func TestInstallLeavesAComputerOfAnotherServerAlone(t *testing.T) {
	o, ran, requests := options(t)
	o.Connected = "https://other.example.org"
	if _, err := Install(context.Background(), o); !errors.Is(err, ErrOtherServer) {
		t.Fatal(err)
	}
	if *requests != 0 || len(*ran) != 0 {
		t.Fatalf("asked %d, ran %q", *requests, *ran)
	}
	if _, err := os.Stat(o.Dir); err == nil {
		t.Fatal("folder made")
	}
}

func TestInstallSaysWhenTheSystemDoesNotAllowTheProgram(t *testing.T) {
	o, _, _ := options(t)
	o.Run = func(context.Context, string, ...string) error {
		return &os.PathError{Op: "fork/exec", Err: syscall.EACCES}
	}
	o.Register = func(string) error { t.Fatal("registered a program that cannot run"); return nil }
	if _, err := Install(context.Background(), o); err == nil || !strings.Contains(err.Error(), "organisation") && !strings.Contains(err.Error(), "does not start") {
		t.Fatal(err)
	}
}

func TestInstallGoesOnWhenTheServiceCannotBeSetUp(t *testing.T) {
	o, _, _ := options(t)
	var said []string
	o.Log = func(s string) { said = append(said, s) }
	o.Run = func(_ context.Context, _ string, args ...string) error {
		if args[0] != "version" {
			return errors.New("no")
		}
		return nil
	}
	if _, err := Install(context.Background(), o); err != nil || !strings.Contains(strings.Join(said, "\n"), "background sync") {
		t.Fatal(err, said)
	}
}

// On Windows the installer registers nothing that starts foxsync: that is asked for on foxsync's page.
func TestWindowsSetupDoesNotRegisterTheBackgroundSync(t *testing.T) {
	old := goos
	t.Cleanup(func() { goos = old })
	goos = "windows"
	o, ran, _ := options(t)
	if _, err := Install(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if want := []string{"version", "register", "install-desktop"}; !slices.Equal(*ran, want) {
		t.Fatalf("steps %q", *ran)
	}
}
