package link

import (
	"net/url"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for arg, want := range map[string]string{
		"foxsync://connect/sync.example.org":      "https://sync.example.org",
		"foxsync://connect/sync.example.org/":     "https://sync.example.org",
		"foxsync://connect/sync.example.org:8443": "https://sync.example.org:8443",
		"foxsync://connect/sync.example.org:443/": "https://sync.example.org",
		"foxsync://connect/xn--bcher-kva.example": "https://xn--bcher-kva.example",
		"":                                                        "",
		"foxsync://connect/":                                      "",
		"foxsync:connect/example.org":                             "",
		"FOXSYNC://connect/example.org":                           "",
		"https://connect/example.org":                             "",
		"foxsync://enroll/example.org":                            "",
		"foxsync://connect/example.org//":                         "",
		"foxsync://connect/example.org/path":                      "",
		"foxsync://connect/example.org?code=1":                    "",
		"foxsync://connect/example.org#x":                         "",
		"foxsync://connect/user@example.org":                      "",
		"foxsync://connect/example.org%2f..":                      "",
		`foxsync://connect/example.org" --unlink "`:               "",
		"foxsync://connect/example.org --unlink":                  "",
		"foxsync://connect/..":                                    "",
		"foxsync://connect/localhost":                             "",
		"foxsync://connect/localhost:8799":                        "",
		"foxsync://connect/a.localhost":                           "",
		"foxsync://connect/localhost.localdomain":                 "",
		"foxsync://connect/127.0.0.1":                             "",
		"foxsync://connect/[::1]":                                 "",
		"foxsync://connect/Example.org":                           "",
		"foxsync://connect/bücher.example":                        "",
		"foxsync://connect/example.org:0":                         "",
		"foxsync://connect/example.org:99999":                     "",
		"foxsync://connect/example.org:":                          "",
		"foxsync://connect/" + strings.Repeat("a.", 5000) + "org": "",
	} {
		got, ok := Parse(arg)
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", arg, got, ok, want)
		}
	}
}

func TestIsLink(t *testing.T) {
	for arg, want := range map[string]bool{"foxsync://connect/a.org": true, "FoxSync:x": true, "foxsync:": true, "foxsync": false, "default": false, "--to": false} {
		if IsLink(arg) != want {
			t.Errorf("%q: %v", arg, !want)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{"foxsync://connect/a.example.org:1", "foxsync://connect/a@b.org", "foxsync://connect/%2e.org", `foxsync://connect/a.org" --x`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, arg string) {
		got, ok := Parse(arg)
		if !ok {
			return
		}
		u, err := url.Parse(got)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(got, " \"'%\\") {
			t.Fatalf("%q gave %q", arg, got)
		}
	})
}
