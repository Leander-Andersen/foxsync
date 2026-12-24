package engine

import (
	"bytes"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/snappy"
)

// large adds a value of its own file, written with that structured clone version.
func (r addonRig) large(dev string, version byte) {
	p := r.path(dev, r.db(dev))
	db, err := sql.Open("sqlite", p)
	if err != nil {
		r.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO object_data VALUES (1,'z','.5',4294967296); INSERT INTO file VALUES(5,1)`); err != nil {
		r.t.Fatal(err)
	}
	var b bytes.Buffer
	w := snappy.NewBufferedWriter(&b)
	_, _ = w.Write(append([]byte{3, 0, version, 0, 0, 0, 0xf1, 0xff}, bytes.Repeat([]byte("large "), 30000)...))
	_ = w.Close()
	f := filepath.Join(filepath.Dir(p), "1.files", "5")
	_ = os.MkdirAll(filepath.Dir(f), 0o700)
	if err := os.WriteFile(f, b.Bytes(), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// Only a large value is in a form B cannot read, and one download fails while B decides that: B must not take the
// database for a readable one and put its own older save over it.
func TestAFailedDownloadDoesNotDecideAHold(t *testing.T) {
	t.Parallel()
	for nth := 1; nth < 9; nth++ {
		t.Run(fmt.Sprint(nth), func(t *testing.T) {
			t.Parallel()
			r := newAddonRig(t)
			_ = os.RemoveAll(filepath.Join(filepath.Dir(r.path("A", r.db("A"))), "1.files"))
			r.saveValue("A", "old", 0)
			r.sync("A")
			r.sync("B")
			r.saveValue("A", "newer", 9)
			r.large("A", 10)
			r.sync("A")
			time.Sleep(1100 * time.Millisecond)
			r.saveValue("B", "older save of B", 0)
			n := 0
			r.ms.setFail(func(w http.ResponseWriter, q *http.Request) bool {
				if q.Method != "GET" || !strings.Contains(q.URL.Path, "/blobs/") {
					return false
				}
				if n++; n != nth {
					return false
				}
				w.WriteHeader(404)
				return true
			})
			r.b.SyncProfile(r.ctx, r.mb) // may fail
			r.ms.setFail(nil)
			r.sync("B")
			r.sync("A")
			if _, _, val := r.value("A"); val != "newer" {
				t.Errorf("A holds %q", val)
			}
		})
	}
}

// The synced database has a newer value version; B's updated browser writes a later layout still, which this agent
// does not look into.
func TestALaterLayoutReleasesAHold(t *testing.T) {
	t.Parallel()
	r := heldRig(t)
	r.update()
	db, err := sql.Open("sqlite", filepath.Join(r.mb.Path, "storage", "permanent", "chrome", "idb", "x.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version=448`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	r.sync("B")
	if _, _, val := r.value("B"); val != "future" {
		t.Errorf("B holds %q", val)
	}
	r.quiet()
}

// A damaged database of Firefox 161 or later cannot be brought to the older form. It does not replace a working one,
// whether this agent or an older one meets it first.
func TestADamagedNewerDatabaseReplacesNothing(t *testing.T) {
	for _, asIs := range []string{"", "1"} {
		r := newAddonRig(t)
		_ = os.RemoveAll(filepath.Join(filepath.Dir(r.path("A", r.db("A"))), "1.files"))
		r.saveValue("A", "old", 0)
		r.sync("A")
		r.sync("B")
		r.saveValue("A", "new", 9)
		p := r.path("A", r.db("A"))
		db, err := sql.Open("sqlite", p)
		if err != nil {
			t.Fatal(err)
		}
		var root int64
		for i := range 200 {
			v := snappy.Encode(nil, fmt.Appendf([]byte{3, 0, 9, 0, 0, 0, 0xf1, 0xff}, "%0900d", i))
			if _, err := db.Exec(`INSERT INTO object_data VALUES (1,?,NULL,?)`, fmt.Sprintf("z%03d", i), v); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.QueryRow(`SELECT rootpage FROM sqlite_master WHERE name='object_data'`).Scan(&root); err != nil {
			t.Fatal(err)
		}
		db.Close()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		copy(b[(root-1)*4096:], bytes.Repeat([]byte{0xff}, 300))
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FOXSYNC_TEST", "1")
		t.Setenv("FOXSYNC_TEST_IDB_AS_IS", asIs)
		r.sync("A")
		t.Setenv("FOXSYNC_TEST_IDB_AS_IS", "")
		r.sync("B")
		if layout, _, val := r.value("B"); layout != 26 || val != "old" {
			t.Errorf("as is %q: B holds layout %d, %q", asIs, layout, val)
		}
		r.quiet()
	}
}
