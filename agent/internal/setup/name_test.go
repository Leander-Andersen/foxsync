package setup

import (
	"net/url"
	"strings"
	"testing"
)

func TestServerFromFileName(t *testing.T) {
	for name, want := range map[string]string{
		"foxsync-setup-sync.example.org.exe":          "https://sync.example.org",
		"foxsync-setup-sync.example.org (1).exe":      "https://sync.example.org",
		"foxsync-setup-sync.example.org(1).exe":       "https://sync.example.org",
		"foxsync-setup-sync.example.org - Copy.exe":   "https://sync.example.org",
		"FoxSync-Setup-Sync.Example.ORG.EXE":          "https://sync.example.org",
		"foxsync-setup-sync.example.org_8443.exe":     "https://sync.example.org:8443",
		"foxsync-setup-sync.example.org_8443 (2).exe": "https://sync.example.org:8443",
		"foxsync-setup-sync.example.org_443.exe":      "https://sync.example.org",
		"foxsync-setup-example.xn--p1ai.exe":          "https://example.xn--p1ai",
		// no address: the field stays empty
		"foxsync-setup.exe":                                 "",
		"foxsync-setup-.exe":                                "",
		"setup-sync.example.org.exe":                        "",
		"foxsync-setup-localhost.exe":                       "",
		"foxsync-setup-127.0.0.1.exe":                       "",
		"foxsync-setup-example.org-1.exe":                   "",
		"foxsync-setup-example..org.exe":                    "",
		"foxsync-setup-example.org..exe":                    "",
		"foxsync-setup--a.example.org.exe":                  "",
		"foxsync-setup-sync.example.org_0.exe":              "",
		"foxsync-setup-sync.example.org_65536.exe":          "",
		"foxsync-setup-sync.example.org_80_81.exe":          "",
		"foxsync-setup-sync.example.org_.exe":               "",
		"foxsync-setup-" + strings.Repeat("a.", 200):        "",
		"foxsync-setup-bücher.example.org.exe":              "",
		"foxsync-setup-" + strings.Repeat("a", 70) + ".org": "",
	} {
		if got := ServerFromFileName(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

func FuzzServerFromFileName(f *testing.F) {
	for _, s := range []string{"foxsync-setup-a.example.org_1.exe", "foxsync-setup-a@b.org", "foxsync-setup-%2e.org", `foxsync-setup-a.org" --x`, "foxsync-setup-..\\..\\a.org"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		got := ServerFromFileName(name)
		if got == "" {
			return
		}
		u, err := url.Parse(got)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" || u.RawQuery != "" || !HostName(u.Hostname()) || Origin(got) != got {
			t.Fatalf("%q gave %q", name, got)
		}
	})
}

func TestPickTakesTheFirstUsableAddress(t *testing.T) {
	a := Addresses{Connected: "https://a.example.org", Policy: "https://b.example.org", Link: "https://c.example.org", MSI: "d.example.org", FileName: "https://e.example.org"}
	check := func(want string, from Source, locked bool) {
		t.Helper()
		if o, f, l := a.Pick(); o != want || f != from || l != locked {
			t.Fatalf("%q %q %v, want %q %q %v", o, f, l, want, from, locked)
		}
	}
	check("https://a.example.org", FromConnected, true)
	a.Connected = ""
	check("https://b.example.org", FromPolicy, true)
	a.Policy = "http://b.example.org"             // unusable counts as none
	check("https://d.example.org", FromMSI, true) // an administrator's address wins over a link
	a.MSI = "ftp://d.example.org"
	check("https://c.example.org", FromLink, false)
	a.Link = "https://user:pw@c.example.org"
	check("https://e.example.org", FromFileName, false)
	a.FileName = ""
	check("", FromNothing, false)
}

func TestLook(t *testing.T) {
	const a, b = "https://a.example.org", "https://b.example.org"
	for _, c := range []struct {
		connected string
		installed bool
		want      string
		found     Found
	}{
		{"", false, a, Nothing}, {"", true, a, NotConnected}, {a, true, a, SameServer}, {a + "/", true, a, SameServer},
		{a, true, "", SameServer}, {a, true, b, OtherServer}, {a, false, b, OtherServer},
	} {
		if got := Look(c.connected, c.installed, c.want); got != c.found {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
