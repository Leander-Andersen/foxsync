package engine

// A changes one line of userChrome.css; which files does B write again?

import (
	"bytes"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestOneLineWritesOneFile(t *testing.T) {
	r := newAddonRig(t)
	writePlaces(t, r.ma, true)
	db, err := sql.Open("sqlite", filepath.Join(r.ma.Path, "places.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, from_visit INTEGER, place_id INTEGER, visit_date INTEGER, visit_type INTEGER, session INTEGER)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	css := filepath.Join("chrome", "userChrome.css")
	for _, v := range []string{"/* 1 */", "/* 2 */"} {
		_ = os.MkdirAll(filepath.Join(r.ma.Path, "chrome"), 0o700)
		_ = os.WriteFile(filepath.Join(r.ma.Path, css), []byte(v), 0o600)
		r.sync("A")
		if v == "/* 1 */" {
			r.sync("B")
			r.sync("B")
		}
	}
	type st struct {
		fi fs.FileInfo
		b  []byte
	}
	look := func() map[string]st {
		out := map[string]st{}
		_ = filepath.WalkDir(r.mb.Path, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				fi, _ := d.Info()
				b, _ := os.ReadFile(p)
				rel, _ := filepath.Rel(r.mb.Path, p)
				out[rel] = st{fi, b}
			}
			return nil
		})
		return out
	}
	before := look()
	r.sync("B")
	n := 0
	for rel, a := range look() {
		if b, ok := before[rel]; ok && !os.SameFile(a.fi, b.fi) && bytes.Equal(a.b, b.b) {
			t.Logf("written again with the same content: %s (%d bytes)", rel, len(a.b))
			n++
		}
	}
	if n > 0 {
		t.Errorf("%d unchanged files were written again for one changed line of CSS", n)
	}
}
