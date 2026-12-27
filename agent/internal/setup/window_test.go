package setup

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"foxsync/internal/release"
)

func TestWindow(t *testing.T) {
	const a, b = "https://a.example.org", "https://b.example.org"
	for name, c := range map[string]struct {
		s        Situation
		address  string
		editable bool
		install  string
		open     bool
		note     string
	}{
		"nothing, a renamed file":  {Situation{}, "", true, "Install", false, "Type the address"},
		"the file name":            {Situation{FileName: a}, "a.example.org", true, "Install", false, "from the name of the file"},
		"a link beats the name":    {Situation{Link: b, FileName: a}, "b.example.org", false, "Install", false, "started this yourself on that website"},
		"installed, not connected": {Situation{Installed: true, FileName: a}, "a.example.org", true, "Install", false, ""},
		"policy":                   {Situation{Policy: b, FileName: a}, "b.example.org", false, "Install", false, "administrator set"},
		"same server":              {Situation{Connected: a, Installed: true, FileName: a}, "a.example.org", false, "Repair", true, ""},
		"no name, connected":       {Situation{Connected: a, Installed: true}, "a.example.org", false, "Repair", true, ""},
		"other server":             {Situation{Connected: a, Installed: true, FileName: b}, "a.example.org", false, "", true, "connected to a.example.org, not to b.example.org. Nothing was changed"},
		"connected, program gone":  {Situation{Connected: a}, "a.example.org", false, "Install", false, ""},
		"as administrator":         {Situation{FileName: a, Elevated: true}, "a.example.org", true, "Install", false, "does not need administrator rights"},
	} {
		w := NewWindow(c.s)
		if w.Address != c.address || w.Editable != c.editable || w.Install != c.install || w.Open != c.open || !strings.Contains(w.Note, c.note) {
			t.Errorf("%s: %+v", name, w)
		}
	}
}

func TestWindowAddress(t *testing.T) {
	w := Window{Editable: true}
	for field, want := range map[string]string{
		"a.example.org": "https://a.example.org", " https://A.example.org/ ": "https://a.example.org", "a.example.org:8443": "",
		"https://a.example.org:8443": "https://a.example.org:8443", "http://127.0.0.1:8799": "http://127.0.0.1:8799",
		"http://a.example.org": "", "": "", "nonsense": "",
	} {
		got, problem := w.Server(field)
		if got != want || (problem == "") != (want != "") {
			t.Errorf("%q: %q %q", field, got, problem)
		}
	}
	locked := Window{Address: "a.example.org"}
	if got, _ := locked.Server("evil.example.org"); got != "https://a.example.org" {
		t.Error("a locked field was changed:", got)
	}
}

func TestPlainError(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("fetch manifest: %w", &url.Error{Op: "Get", URL: "x", Err: errors.New("dial tcp")}), "Could not reach a.example.org"},
		{fmt.Errorf("x: %w", release.ErrBadSignature), "could not be verified"},
		{errors.New("fetch manifest: GET /agent/manifest.json: HTTP 404"), "did not answer like a foxsync server"},
		{errors.New("cannot write"), "Cannot write"},
	} {
		if got := PlainError(c.err, "https://a.example.org"); !strings.Contains(got, c.want) || strings.Contains(got, "dial tcp") {
			t.Errorf("%v: %q", c.err, got)
		}
	}
}
