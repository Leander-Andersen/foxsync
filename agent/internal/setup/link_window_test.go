package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"foxsync/internal/release"
)

// A window opened by a link says that a website asks, shows whose the address is, and vouches for nothing.
func TestWindowFromALinkSaysAWebsiteAsks(t *testing.T) {
	long := "https://foxsync.company.example.org." + strings.Repeat("login-session-secure.", 8) + "evil.example"
	w := NewWindow(Situation{Link: long})
	if !w.Website || w.Editable || !strings.Contains(w.Heading, "website") || strings.Contains(w.Note, "administrator") {
		t.Fatalf("%+v", w)
	}
	if w.Domain != "evil.example" || "https://"+w.Address != long {
		t.Fatalf("%q of %q", w.Domain, w.Address)
	}
	for _, line := range strings.Split(Wrap(w.Address, 46), "\r\n") {
		if len(line) > 46 {
			t.Error("a line is cut off:", line)
		}
	}
	if got := strings.ReplaceAll(Wrap(w.Address, 46), "\r\n", ""); got != w.Address {
		t.Error("wrapping lost something:", got)
	}
	if w = NewWindow(Situation{Link: "https://sync.xn--bcher-kva.example"}); !strings.Contains(w.Note, "xn--") {
		t.Errorf("punycode is not pointed out: %+v", w)
	}
}

func TestWindowKeepsTheAdministratorsAddressAgainstALink(t *testing.T) {
	const company, evil = "https://sync.company.example.org", "https://evil.example"
	for name, s := range map[string]Situation{
		"MSI":    {Link: evil, MSI: company},
		"policy": {Link: evil, Policy: company, Installed: true},
	} {
		w := NewWindow(s)
		if w.Address != "sync.company.example.org" || w.Editable || w.Install != "" || w.Website ||
			!strings.Contains(w.Note, "sync.company.example.org") || !strings.Contains(w.Note, "evil.example") {
			t.Errorf("%s: %+v", name, w)
		}
	}
	if w := NewWindow(Situation{Link: company, MSI: company}); w.Website || w.Install != "Install" || !strings.Contains(w.Note, "administrator set") {
		t.Errorf("the company's own link: %+v", w)
	}
}

func TestWindowOfABrokenOwnCopyRepairs(t *testing.T) {
	const a = "https://a.example.org"
	w := NewWindow(Situation{Connected: a, Installed: true, Broken: "It does not start."})
	if w.Install != "Repair" || w.Open || !strings.Contains(w.Note, "It does not start.") {
		t.Fatalf("%+v", w)
	}
}

func TestOneSpellingOfAServer(t *testing.T) {
	for _, a := range []string{"https://sync.example.org:443", "https://Sync.Example.org", "https://sync.example.org/", "sync.example.org",
		"https://sync.example.org.", " https://sync.example.org ", "Sync.Example.ORG."} {
		if o := Origin(a); o != "https://sync.example.org" {
			t.Errorf("%q -> %q", a, o)
		}
	}
	if Origin("http://127.0.0.1:8799") != "http://127.0.0.1:8799" || Origin("http://[::1]:80") != "http://[::1]" {
		t.Error(Origin("http://127.0.0.1:8799"), Origin("http://[::1]:80"))
	}
}

func TestDomain(t *testing.T) {
	for host, want := range map[string]string{"example.org": "example.org", "sync.example.org:8443": "example.org",
		"a.b.example.co.uk": "example.co.uk", "me.github.io": "me.github.io", "x.y.evil.pages.dev": "evil.pages.dev"} {
		if got := Domain(host); got != want {
			t.Errorf("%s: %s, want %s", host, got, want)
		}
	}
}

// A full disk, a refused folder or a blocked program is not an unreachable server.
func TestPlainErrorOfLocalFailures(t *testing.T) {
	d := t.TempDir()
	os.Chmod(d, 0o500)
	file, refused := os.CreateTemp(d, "x")
	if refused == nil { // Windows, root: the folder takes files all the same
		file.Close()
	}
	bad := filepath.Join(t.TempDir(), "p.exe")
	os.WriteFile(bad, []byte("garbage"), 0o755)
	broken := exec.CommandContext(context.Background(), bad).Run()
	for _, c := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("download: %w", &os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}), "free space"},
		{fmt.Errorf("cannot write next to d: %w", &os.PathError{Op: "open", Path: "x", Err: syscall.EACCES}), "did not allow"},
		{fmt.Errorf("%w: %w", ErrDoesNotStart, &os.PathError{Op: "fork/exec", Path: "x", Err: syscall.EPERM}), "does not start"},
		{refused, "foxsync"},
		{broken, "could not write or start"},
	} {
		if c.err == nil {
			continue // root may write anywhere
		}
		if s := PlainError(c.err, "https://sync.example.org"); strings.HasPrefix(s, "Could not reach") || !strings.Contains(s, c.want) || strings.Contains(s, "fork/exec") {
			t.Errorf("%v\n   -> %s", c.err, s)
		}
	}
}

// The setup program says which version it is about to install when the server's is older than itself.
func TestInstallAsksBeforeAnOlderVersion(t *testing.T) {
	o, ran, _ := options(t)
	o.Updater.Current = "1.3.0"
	var older *OlderError
	if _, err := Install(context.Background(), o); !errors.As(err, &older) || older.Offered != "1.2.3" || !strings.Contains(older.Error(), "1.2.3") {
		t.Fatal(err)
	}
	if len(*ran) != 0 {
		t.Fatalf("ran %q", *ran)
	}
	if _, err := os.Stat(filepath.Join(o.Dir, release.ProgramName(release.WindowsFile))); err == nil {
		t.Fatal("installed without asking")
	}
	o.OlderOK = true
	if r, err := Install(context.Background(), o); err != nil || r.Version != "1.2.3" {
		t.Fatal(r, err)
	}
}

// A repair leaves off what the person switched off; a first install does not.
func TestRepairRespectsWhatWasSwitchedOff(t *testing.T) {
	o, ran, _ := options(t)
	o.Off = func(string) bool { return true }
	if _, err := Install(context.Background(), o); err != nil || !slices.Contains(*ran, "install-service") || !slices.Contains(*ran, "install-desktop") {
		t.Fatal("a first install", err, *ran)
	}
	*ran = nil
	if _, err := Install(context.Background(), o); err != nil || slices.Contains(*ran, "install-service") || slices.Contains(*ran, "install-desktop") {
		t.Fatal("a repair", err, *ran)
	}
}
