// Package hwid finds out which parts of this computer could identify it (design 0.13, section 7).
//
// The raw values (serial numbers, addresses, the system UUID) exist only in a Reading, between
// reading the hardware and Build. A Part, which is what gets printed, holds a hash and no value.
package hwid

import (
	"crypto/sha256"
	"encoding/hex"
)

// Kind says what a value is. It is part of the hash, so only equal kinds can match.
type Kind string

const (
	NIC        Kind = "nic"         // permanent address of a network card
	Disk       Kind = "disk"        // serial number of a disk
	DiskID     Kind = "disk-id"     // EUI-64 or NGUID of an NVMe disk
	Board      Kind = "board"       // serial number of the mainboard
	SystemUUID Kind = "system-uuid" // SMBIOS system UUID
)

// TrialSalt stands where the server's salt will be: the trial sends nothing, so it has none.
const TrialSalt = "foxsync-hardware-trial"

// Reading is one value as a system gave it.
type Reading struct {
	Kind    Kind
	Where   string // interface, disk or table it came from; never the value itself
	Value   string // raw: never print, log or send
	ATA     bool   // a disk behind an ATA or SATA port
	LeftOut string // why the part does not count, although it was read
	Unread  string // why it could not be read
}

// State of a part.
type State string

const (
	OK      State = "ok"
	Filler  State = "filler value"
	LeftOut State = "not used"
	Unread  State = "not readable"
)

// Part is a Reading with the value replaced by its hash.
type Part struct {
	Kind  Kind
	Where string
	State State
	Why   string
	Hash  string // full hex SHA-256, empty without a usable value
}

// Short is the start of the hash, to compare by eye.
func (p Part) Short() string {
	if len(p.Hash) < 8 {
		return ""
	}
	return p.Hash[:8]
}

// Hash is the value the client would send (design 0.13, 7.3).
func Hash(salt string, kind Kind, normalised string) string {
	s := sha256.Sum256([]byte("foxsync-hw-1|" + salt + "|" + string(kind) + "|" + normalised))
	return hex.EncodeToString(s[:])
}

// Build turns readings into parts. The same value of the same kind from the same place is listed once.
func Build(salt string, readings []Reading) []Part {
	var out []Part
	seen := map[[3]string]bool{}
	for _, r := range readings {
		p := Part{Kind: r.Kind, Where: r.Where}
		if r.Unread != "" {
			p.State, p.Why = Unread, r.Unread
			out = append(out, p)
			continue
		}
		kind, value, why := normalise(r)
		p.Kind = kind
		switch {
		case why != "":
			p.State, p.Why = Filler, why
		case r.LeftOut != "":
			// the hash is still shown: in a trial it tells whether the rule was right
			p.State, p.Why, p.Hash = LeftOut, r.LeftOut, Hash(salt, kind, value)
		default:
			p.State, p.Hash = OK, Hash(salt, kind, value)
		}
		if p.Hash != "" {
			k := [3]string{p.Where, string(p.Kind), p.Hash}
			if seen[k] {
				continue
			}
			seen[k] = true
		}
		out = append(out, p)
	}
	return out
}
