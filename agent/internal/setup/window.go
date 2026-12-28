package setup

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"strings"

	"foxsync/internal/release"
)

// What the setup window shows (DESIGN section 102.2), apart from drawing it, so that it is tested on every system.

// WindowTitle is also how a second start finds the first window.
const WindowTitle = "Install foxsync"

// Situation is what setup meets.
type Situation struct {
	Connected string // the server this computer is set up with ("" none)
	Installed bool   // the program is in the person's folder
	Broken    string // why that program cannot be used ("" it can, or there is none)
	Policy    string // an administrator's address
	Link      string // from a foxsync:// link
	MSI       string // what the installer of the computer was given
	FileName  string // from the setup file's name
	Elevated  bool   // started as administrator
}

// Actions are what the buttons do.
type Actions struct {
	// Install puts foxsync into place from origin and opens it; log takes the progress lines.
	Install func(ctx context.Context, origin string, log func(string)) error
	// Open opens the installed foxsync.
	Open func() error
}

// Window is one state of the window.
type Window struct {
	Heading  string
	Note     string // under the address
	Address  string // what the field starts with
	Editable bool
	Install  string // the label of the button that installs ("" none): "Install" or "Repair"
	Open     bool   // there is a button that opens the installed foxsync
	Website  bool   // a website asks: Cancel is the default button
	Domain   string // whose the address is, shown large where nobody vouches for it ("" not shown)
	Auto     bool   // the button's action starts by itself when the window opens
}

// Shown is how an address is written in the window: the bare host, plain http (this computer itself) in full.
func Shown(origin string) string { return strings.TrimPrefix(origin, "https://") }

// NewWindow decides what to offer.
func NewWindow(s Situation) Window {
	addr, from, locked := Addresses{Connected: s.Connected, Policy: s.Policy, Link: s.Link, MSI: s.MSI, FileName: s.FileName}.Pick()
	w := Window{Heading: "Install foxsync", Address: Shown(addr), Editable: !locked && from != FromLink, Install: "Install"}
	switch from {
	case FromLink:
		w.Heading, w.Website = "A website asks to connect this computer", true
		w.Note = "Only go on if you started this yourself on that website. If you did not, press Cancel."
	case FromFileName:
		w.Note = "This address comes from the name of the file you started. Check it before you go on."
	case FromPolicy, FromMSI:
		w.Note = "Your administrator set this address."
	case FromNothing:
		w.Note = "Type the address of the foxsync server you use, like sync.example.org."
	}
	if (from == FromLink || from == FromFileName) && addr != "" {
		host := strings.TrimPrefix(strings.TrimPrefix(addr, "https://"), "http://")
		w.Domain = Domain(host)
		if Punycode(host) {
			w.Note += " Parts that begin with xn-- are written in another alphabet and can look like other names."
		}
	}
	// what was asked for, to tell a computer of another server
	want, _, _ := Addresses{Link: s.Link, FileName: s.FileName}.Pick()
	link := Origin(s.Link)
	switch found := Look(s.Connected, s.Installed, want); {
	case found == SameServer:
		w.Heading, w.Note, w.Install, w.Open, w.Website, w.Domain = "foxsync is installed.", "", "Repair", true, false, ""
		if !s.Installed {
			w.Heading, w.Note, w.Install, w.Open = "Install foxsync", "This computer is set up with this server already.", "Install", false
		}
	case found == OtherServer:
		w.Heading, w.Website, w.Domain = "foxsync is connected to another server", false, ""
		w.Note = "This computer is connected to " + Shown(Origin(s.Connected)) + ", not to " + Shown(want) +
			". Nothing was changed. To change the address: in foxsync, Settings, Change address."
		w.Install, w.Open = "", s.Installed
	case (from == FromPolicy || from == FromMSI) && link != "" && link != addr:
		w.Heading, w.Install, w.Open = "This link is for another server", "", s.Installed
		w.Note = "Your administrator set the server of this computer to " + Shown(addr) + ". The link was for " +
			Shown(link) + ". Nothing was changed."
	}
	if s.Broken != "" && w.Install != "" {
		w.Note = strings.TrimSpace(s.Broken + " " + w.Note)
		w.Install, w.Open = "Repair", false
		if !w.Website {
			w.Heading = "foxsync needs a repair"
		}
	}
	if s.Elevated {
		w.Note = strings.TrimSpace(w.Note + " foxsync is installed for this account only; it does not need administrator rights.")
	}
	return w
}

// Server is the address to install from, given what the field holds, or what to tell the person.
func (w Window) Server(field string) (origin, problem string) {
	if !w.Editable {
		field = w.Address
	}
	if o := Origin(field); o != "" {
		return o, ""
	}
	return "", "Enter the address of your foxsync server, like sync.example.org."
}

// ErrDoesNotStart: the installed program is there and cannot be run.
var ErrDoesNotStart = errors.New("foxsync was installed but does not start (antivirus software may have blocked it)")

// Notice is an end of setup that is not a failure of it: the window and the page show the words.
type Notice string

func (n Notice) Error() string { return string(n) }

// PlainError says what went wrong in words for a person.
func PlainError(err error, origin string) string {
	var ue *url.Error
	var oe *net.OpError
	var pe *os.PathError
	switch {
	case errors.As(err, &ue) || errors.As(err, &oe) || errors.Is(err, io.ErrUnexpectedEOF):
		return "Could not reach " + Shown(origin) + ". Check the address and your connection, then try again."
	case errors.Is(err, release.ErrBadSignature) || errors.Is(err, release.ErrBelowFloor) || errors.Is(err, release.ErrTargetMismatch):
		return "The download from " + Shown(origin) + " could not be verified, so nothing was installed."
	case diskFull(err):
		return "There is not enough free space on this computer. Free some space, then try again."
	case errors.Is(err, ErrDoesNotStart):
		return "foxsync was installed but does not start. Antivirus software may have blocked it; look at its history."
	case errors.Is(err, os.ErrPermission):
		return "This computer did not allow foxsync to write or start its files. Antivirus software or a rule of your organisation may be the reason."
	case errors.As(err, &pe):
		return "foxsync could not write or start a file on this computer. Antivirus software may be the reason."
	case strings.Contains(err.Error(), "fetch manifest"):
		return Shown(origin) + " did not answer like a foxsync server. Check the address."
	}
	s := err.Error()
	return strings.ToUpper(s[:1]) + s[1:]
}
