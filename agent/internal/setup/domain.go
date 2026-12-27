package setup

import (
	"net"
	"strings"
)

// shared are endings under which anybody can have a name: what counts is the label before them as well.
var shared = []string{"github.io", "gitlab.io", "pages.dev", "workers.dev", "web.app", "firebaseapp.com", "appspot.com",
	"azurewebsites.net", "cloudapp.net", "herokuapp.com", "netlify.app", "vercel.app", "onrender.com", "fly.dev",
	"duckdns.org", "ddns.net", "trycloudflare.com", "ngrok.io", "ngrok.app", "ngrok-free.app", "amazonaws.com"}

// Domain is the end of a host name that says whose it is, roughly what somebody registered: the thing a person has to
// recognise in a long address. There is no list of all public endings here, so it is the last two labels, three for
// endings like co.uk and for services that give names away.
func Domain(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	labels := strings.Split(strings.TrimSuffix(strings.ToLower(host), "."), ".")
	n := 2
	for _, s := range shared {
		if strings.HasSuffix("."+strings.Join(labels, "."), "."+s) {
			n = strings.Count(s, ".") + 2
		}
	}
	if k := len(labels); n == 2 && k > 2 && len(labels[k-1]) == 2 {
		switch labels[k-2] {
		case "co", "com", "net", "org", "gov", "ac", "edu", "or", "ne":
			n = 3
		}
	}
	return strings.Join(labels[max(0, len(labels)-n):], ".")
}

// Punycode reports whether a host has a part written in another alphabet.
func Punycode(host string) bool {
	return strings.HasPrefix(host, "xn--") || strings.Contains(host, ".xn--")
}

// Wrap breaks a long address into lines of at most width characters, after a dot where there is one, so that none of
// it is cut off.
func Wrap(address string, width int) string {
	var lines []string
	for len(address) > width {
		i := strings.LastIndexByte(address[:width], '.') + 1
		if i <= width/2 {
			i = width
		}
		lines, address = append(lines, address[:i]), address[i:]
	}
	return strings.Join(append(lines, address), "\r\n")
}
