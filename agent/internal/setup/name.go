// Package setup is what an installer does (DESIGN section 102): which server, what is on this computer already, and the
// steps that put foxsync into the person's own folder.
package setup

import (
	"regexp"
	"strconv"
	"strings"
)

// NamePrefix is how the file name of the setup program starts.
const NamePrefix = "foxsync-setup"

var labelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

var tldRE = regexp.MustCompile(`^([a-z]{2,63}|xn--[a-z0-9-]{1,59})$`)

// HostName reports whether h is a lower-case ASCII host name with a dot and a last label of letters (or punycode). An IP
// address, "localhost" and a bare word are not.
func HostName(h string) bool {
	if len(h) > 253 {
		return false
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 || !tldRE.MatchString(labels[len(labels)-1]) {
		return false
	}
	for _, l := range labels {
		if !labelRE.MatchString(l) {
			return false
		}
	}
	return true
}

// Port reports whether p is a port number as written in an address.
func Port(p string) bool {
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == p
}

// ServerFromFileName reads the server from a name like foxsync-setup-<host>[_<port>].exe (or .msi), or "" when the name says none.
// Only the start counts, up to the first character that cannot be in it, so "… (1).exe" and "… - Copy.exe" work. It is a
// suggestion that the person confirms, never proof: anybody can rename a file.
func ServerFromFileName(name string) string {
	s, ok := strings.CutPrefix(strings.ToLower(name), NamePrefix+"-")
	if !ok {
		return ""
	}
	s = strings.TrimSuffix(strings.TrimSuffix(s, ".exe"), ".msi")
	if i := strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_')
	}); i >= 0 {
		s = s[:i]
	}
	host, port, hasPort := strings.Cut(s, "_")
	if !HostName(host) || hasPort && !Port(port) {
		return ""
	}
	if hasPort && port != "443" {
		host += ":" + port
	}
	return "https://" + host
}
