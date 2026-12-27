// Package link reads the foxsync:// link that a website uses to ask this computer to connect (DESIGN section 102.5).
//
//	foxsync://connect/<host>[:<port>]
//
// The link is input from anybody: nothing in it is decoded, nothing but a server's address is accepted, and reading it
// changes and contacts nothing.
package link

import (
	"strings"

	"foxsync/internal/setup"
)

const (
	// Scheme is the URL scheme that is registered for foxsync.
	Scheme = "foxsync"
	prefix = Scheme + "://connect/"
	maxLen = 300
)

// IsLink reports whether an argument is meant as a link, good or not.
func IsLink(arg string) bool {
	return len(arg) > len(Scheme) && strings.EqualFold(arg[:len(Scheme)+1], Scheme+":")
}

// Parse returns the server a link names, always https. ok is false for anything that is not exactly such a link, and
// for this computer itself.
func Parse(arg string) (origin string, ok bool) {
	rest, found := strings.CutPrefix(arg, prefix)
	if !found || len(arg) > maxLen {
		return "", false
	}
	rest = strings.TrimSuffix(rest, "/") // browsers may add it
	host, port, hasPort := strings.Cut(rest, ":")
	if !setup.HostName(host) || hasPort && !setup.Port(port) || host == "localhost.localdomain" || strings.HasSuffix(host, ".localhost") {
		return "", false
	}
	if hasPort && port != "443" {
		host += ":" + port
	}
	return "https://" + host, true
}
