package setup

import (
	"net"
	"strings"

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
	}{{a.Connected, FromConnected}, {a.Policy, FromPolicy}, {a.MSI, FromMSI}, {a.Link, FromLink}, {a.FileName, FromFileName}} {
		if o := Origin(c.v); o != "" {
			return o, c.from, c.from == FromConnected || c.from == FromPolicy || c.from == FromMSI
		}
	}
	return "", FromNothing, false
}

// AdminServer is the address an administrator gave this computer, by policy or to the installer ("" none). It always
// wins: over a link, a file name and what a person types.
func AdminServer() string {
	o, _, _ := Addresses{Policy: PolicyServer(), MSI: InstallerServer()}.Pick()
	return o
}

// Origin is raw as a server address (https, or http for this computer itself), or "". A bare host means https. One
// server has one spelling: small letters, no final dot, no default port, no slash. Addresses are compared only as
// what this returns.
func Origin(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if !strings.Contains(s, "://") {
		if !HostName(strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".")) {
			return ""
		}
		s = "https://" + s
	}
	u, err := api.ParseServer(s)
	if err != nil {
		return ""
	}
	host, port := strings.TrimSuffix(u.Hostname(), "."), u.Port()
	if host == "" {
		return ""
	}
	if u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80" {
		port = ""
	}
	switch {
	case port != "":
		u.Host = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		u.Host = "[" + host + "]"
	default:
		u.Host = host
	}
	return u.String()
}
