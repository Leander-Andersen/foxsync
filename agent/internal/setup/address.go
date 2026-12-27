package setup

import (
	"foxsync/internal/api"
)

// Source says where the suggested address comes from.
type Source string

const (
	FromNothing   Source = ""
	FromConnected Source = "connected" // this computer is set up with it; only Settings, Change address changes it
	FromPolicy    Source = "policy"
	FromLink      Source = "link"
	FromMSI       Source = "installer"
	FromFileName  Source = "file name"
)

// Addresses are the places an address can come from, strongest first. Empty and unusable values count as none.
type Addresses struct {
	Connected, Policy, Link, MSI, FileName string
}

// Pick is the first usable address and whether the person may type another one (DESIGN section 102.1).
func (a Addresses) Pick() (origin string, from Source, locked bool) {
	for _, c := range []struct {
		v    string
		from Source
	}{{a.Connected, FromConnected}, {a.Policy, FromPolicy}, {a.Link, FromLink}, {a.MSI, FromMSI}, {a.FileName, FromFileName}} {
		if o := Origin(c.v); o != "" {
			return o, c.from, c.from == FromConnected || c.from == FromPolicy
		}
	}
	return "", FromNothing, false
}

// Origin is raw as a server address (https, or http for this computer itself), or "". A bare host means https.
func Origin(raw string) string {
	if raw == "" {
		return ""
	}
	if HostName(raw) {
		raw = "https://" + raw
	}
	u, err := api.ParseServer(raw)
	if err != nil {
		return ""
	}
	return u.String()
}
