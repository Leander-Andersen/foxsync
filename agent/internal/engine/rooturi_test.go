package engine

// The profile folder on computer A has a space in its name (Firefox makes such folders
// from the profile's name: "abcd1234.Work stuff"); B's has none.

import (
	"archive/zip"
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestAFolderWithASpaceMakesNoNewVersions(t *testing.T) {
	r := newStickRig(t)
	at := filepath.Join(filepath.Dir(r.ma.Path), "abcd1234.Work stuff")
	if err := os.Rename(r.ma.Path, at); err != nil {
		t.Fatal(err)
	}
	r.ma.Path = at
	if err := r.a.St.SetBase(r.ma.Key(), "common", r.head()); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create("manifest.json")
	_, _ = w.Write([]byte(`{"manifest_version":2,"name":"a","version":"1.0"}`))
	_ = z.Close()
	_ = os.MkdirAll(filepath.Join(at, "extensions"), 0o700)
	_ = os.WriteFile(filepath.Join(at, "extensions", "a@example.org.xpi"), b.Bytes(), 0o600)
	uri := (&url.URL{Path: at}).EscapedPath() // as Firefox writes it
	_ = os.WriteFile(filepath.Join(at, "extensions.json"), []byte(`{"schemaVersion":37,"addons":[{"id":"a@example.org","type":"extension","location":"app-profile","active":true,"version":"1.0","path":"`+at+`/extensions/a@example.org.xpi","rootURI":"jar:file://`+uri+`/extensions/a@example.org.xpi!/"}]}`), 0o600)
	oa := r.a.syncProfile(r.ctx, r.ma)
	ob := r.b.syncProfile(r.ctx, r.mb)
	if oa.Err != nil || ob.Err != nil {
		t.Fatal(oa.Err, ob.Err)
	}
	got, err := os.ReadFile(filepath.Join(r.mb.Path, "extensions.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("B: %s", got)
	if strings.Contains(string(got), "Work%20stuff") {
		t.Errorf("B's extensions.json points at A's folder")
	}
	// Each browser puts its own address back when it runs (seen with Firefox ESR). Nobody changes anything.
	browser := func(dir string) {
		p := filepath.Join(dir, "extensions.json")
		b, _ := os.ReadFile(p)
		own := `"rootURI":"jar:file://` + (&url.URL{Path: dir}).EscapedPath() + `/extensions/a@example.org.xpi!/"`
		b = regexp.MustCompile(`"rootURI":"[^"]*"`).ReplaceAllLiteral(b, []byte(own))
		_ = os.WriteFile(p, b, 0o600)
	}
	first, versions := r.head(), 0
	for i := 0; i < 5; i++ {
		browser(r.mb.Path)
		if o := r.b.syncProfile(r.ctx, r.mb); o.Err != nil {
			t.Fatal(o.Err)
		}
		if h := r.head(); h != first {
			first, versions = h, versions+1
		}
		browser(r.ma.Path)
		if o := r.a.syncProfile(r.ctx, r.ma); o.Err != nil {
			t.Fatal(o.Err)
		}
		if h := r.head(); h != first {
			first, versions = h, versions+1
		}
	}
	if versions > 1 {
		t.Errorf("%d new versions in 5 rounds in which nobody changed anything", versions)
	}
}
