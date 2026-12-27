package setup

import (
	"errors"
	"net"
	"net/url"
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
	Policy    string // an administrator's address
	Link      string // from a foxsync:// link
	MSI       string // what the installer of the computer was given
	FileName  string // from the setup file's name
	Elevated  bool   // started as administrator
}

// Window is one state of the window.
type Window struct {
	Heading  string
	Note     string // under the field
	Address  string // what the field starts with
	Editable bool
	Install  string // the label of the button that installs ("" none): "Install" or "Repair"
	Open     bool   // there is a button that opens the installed foxsync
}

const addressNote = "Your administrator or the website you downloaded this from gave you this address."

// Shown is how an address is written in the window: the bare host, plain http (this computer itself) in full.
func Shown(origin string) string { return strings.TrimPrefix(origin, "https://") }

// NewWindow decides what to offer.
func NewWindow(s Situation) Window {
	addr, _, locked := Addresses{Connected: s.Connected, Policy: s.Policy, Link: s.Link, MSI: s.MSI, FileName: s.FileName}.Pick()
	w := Window{Heading: "Install foxsync", Note: addressNote, Address: Shown(addr), Editable: !locked, Install: "Install"}
	// what was asked for, to tell a computer of another server
	want, _, _ := Addresses{Link: s.Link, FileName: s.FileName}.Pick()
	switch Look(s.Connected, s.Installed, want) {
	case SameServer:
		w.Heading, w.Note, w.Install, w.Open = "foxsync is installed.", "", "Repair", true
		if !s.Installed {
			w.Heading, w.Note, w.Install, w.Open = "Install foxsync", "This computer is set up with this server already.", "Install", false
		}
	case OtherServer:
		w.Heading = "foxsync is connected to another server"
		w.Note = "This computer is connected to " + Shown(Origin(s.Connected)) + ", not to " + Shown(want) +
			". Nothing was changed. To change the address: in foxsync, Settings, Change address."
		w.Install, w.Open = "", s.Installed
	default:
		if locked {
			w.Note = "Your administrator set this address."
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
	if o := Origin(strings.ToLower(strings.TrimRight(strings.TrimSpace(field), "/"))); o != "" {
		return o, ""
	}
	return "", "Enter the address of your foxsync server, like sync.example.org."
}

// PlainError says what went wrong in words for a person.
func PlainError(err error, origin string) string {
	var ue *url.Error
	var ne net.Error
	switch {
	case errors.As(err, &ue) || errors.As(err, &ne):
		return "Could not reach " + Shown(origin) + ". Check the address and your connection, then try again."
	case errors.Is(err, release.ErrBadSignature) || errors.Is(err, release.ErrBelowFloor) || errors.Is(err, release.ErrTargetMismatch):
		return "The download from " + Shown(origin) + " could not be verified, so nothing was installed."
	case strings.Contains(err.Error(), "fetch manifest"):
		return Shown(origin) + " did not answer like a foxsync server. Check the address."
	}
	s := err.Error()
	return strings.ToUpper(s[:1]) + s[1:]
}
