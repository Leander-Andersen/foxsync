package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"foxsync/internal/release"
)

// goos is a variable for tests.
var goos = runtime.GOOS

// Found is what setup meets on the computer.
type Found int

const (
	Nothing      Found = iota // no foxsync in the person's folder
	NotConnected              // installed, not set up with a server
	SameServer                // set up with the server asked for: repair
	OtherServer               // set up with another server: nothing is changed
)

// Look says what is there. connected is the server this computer is set up with ("" none), installed whether the program
// is in the person's folder, want the server asked for ("" none yet).
func Look(connected string, installed bool, want string) Found {
	switch {
	case connected != "" && want != "" && Origin(connected) != want:
		return OtherServer
	case connected != "":
		return SameServer
	case installed:
		return NotConnected
	}
	return Nothing
}

// ErrOtherServer: this computer is set up with another server.
var ErrOtherServer = errors.New("this computer is connected to another server")

// Options of one setup.
type Options struct {
	Dir       string // the person's program folder
	Connected string // the server this computer is set up with ("" none)
	Server    string // the server to install from
	// Updater downloads and checks, as an update does. Its Server is Options.Server.
	Updater *release.Updater
	// Register makes the installed program known to the system (PATH, Start menu).
	Register func(dir string) error
	// Run runs the installed program and waits for it.
	Run func(ctx context.Context, exe string, args ...string) error
	Log func(string)
	// OlderOK: the person saw that the server's version is older than this program and wants it.
	OlderOK bool
	// Off says whether the person switched off what this step sets up (nil: nothing is).
	Off func(step string) bool
}

// OlderError: the server offers a version older than the program that is installing.
type OlderError struct{ Offered, Have string }

func (e *OlderError) Error() string {
	return "The server offers foxsync " + e.Offered + ", which is older than this setup program (" + e.Have + ")."
}

// Result of a setup.
type Result struct {
	Exe     string // the installed program
	Version string // the installed version
	Changed bool   // program files were put in place
}

// Install downloads the server's version into the person's folder and registers it: the same for a first install and a
// repair. Settings, keys and links are never touched. What fails after the program is in place is logged and left for
// foxsync's own repairs, except a program that the system does not allow to run.
func Install(ctx context.Context, o Options) (*Result, error) {
	if o.Connected != "" && Origin(o.Connected) != o.Server {
		return nil, fmt.Errorf("%w: it is connected to %s, not to %s. Nothing was changed. To change the address: in foxsync, Settings, Change address",
			ErrOtherServer, o.Connected, o.Server)
	}
	o.Log("Checking " + o.Server)
	m, err := o.Updater.Fetch(ctx)
	if err != nil {
		return nil, err
	}
	exe := filepath.Join(o.Dir, release.ProgramName(o.Updater.File))
	_, serr := os.Stat(exe)
	repair := serr == nil
	if c, err := release.Compare(m.Version, o.Updater.Current); err == nil && c < 0 && release.InstalledVersion(exe) != m.Version {
		older := &OlderError{Offered: m.Version, Have: o.Updater.Current}
		if !o.OlderOK {
			return nil, older
		}
		o.Log(older.Error())
	}
	o.Log("Downloading foxsync " + m.Version)
	r, err := o.Updater.InstallInto(ctx, m, o.Dir)
	if err != nil {
		return nil, err
	}
	res := &Result{Exe: exe, Version: m.Version, Changed: r.Updated}
	if !r.Updated && r.From != "" && r.From != m.Version {
		res.Version = r.From
		o.Log("A newer foxsync (" + r.From + ") is installed already; it stays")
	}
	if err := o.Run(ctx, res.Exe, "version"); err != nil {
		if blockedByPolicy(err) {
			return nil, errors.New("your organisation does not allow programs in your own folder, so foxsync cannot run; ask your administrator")
		}
		return nil, fmt.Errorf("%w: %w", ErrDoesNotStart, err)
	}
	o.Log("Setting up")
	if err := o.Register(o.Dir); err != nil {
		o.Log("Could not add foxsync to the Start menu or the PATH: " + err.Error())
	}
	for _, step := range []struct{ cmd, what string }{{"install-service", "the background sync"}, {"install-desktop", "the start at sign-in"}} {
		if repair && o.Off != nil && o.Off(step.cmd) { // switched off by the person: a repair leaves it off
			continue
		}
		if goos == "windows" && step.cmd == "install-service" { // starting at sign-in is asked for, on foxsync's page
			continue
		}
		if err := o.Run(ctx, res.Exe, step.cmd); err != nil {
			o.Log("Could not set up " + step.what + " now; foxsync tries again by itself once it runs")
		}
	}
	return res, nil
}
