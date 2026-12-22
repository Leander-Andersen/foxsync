package engine

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const addonID = "addon@example.org"

var addonUUID = map[string]string{"A": "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa", "B": "bbbbbbbb-1111-4111-8111-bbbbbbbbbbbb"}

// addonRig is two computers with one add-on; A has saved "v1" with one blob file and both have synced.
type addonRig struct {
	*stickRig
	t *testing.T
}

func (r addonRig) path(dev, rel string) string {
	m := r.ma
	if dev == "B" {
		m = r.mb
	}
	return filepath.Join(m.Path, filepath.FromSlash(rel))
}

func (r addonRig) db(dev string) string {
	return "storage/default/moz-extension+++" + addonUUID[dev] + "/idb/1.sqlite"
}
func (r addonRig) rules(dev string) string { return "extension-dnr/" + addonUUID[dev] + ".json.lz4" }

func (r addonRig) save(dev, val string, ids ...int) {
	p := r.path(dev, r.db(dev))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		r.t.Fatal(err)
	}
	_ = os.Remove(p)
	db, err := sql.Open("sqlite", p)
	if err != nil {
		r.t.Fatal(err)
	}
	defer db.Close()
	q := `PRAGMA user_version=416; CREATE TABLE database(name TEXT PRIMARY KEY, origin TEXT NOT NULL, version INTEGER) WITHOUT ROWID;
		CREATE TABLE object_data(key TEXT, data TEXT); CREATE TABLE file(id INTEGER PRIMARY KEY, refcount INTEGER NOT NULL);
		INSERT INTO database VALUES ('v', 'moz-extension://` + addonUUID[dev] + `', 1); INSERT INTO object_data VALUES ('settings', '` + val + `');`
	for _, i := range ids {
		q += fmt.Sprintf("INSERT INTO file VALUES (%d, 1);", i)
	}
	if _, err := db.Exec(q); err != nil {
		r.t.Fatal(err)
	}
}

func (r addonRig) saved(dev string) (v string) {
	db, _ := sql.Open("sqlite", r.path(dev, r.db(dev)))
	defer db.Close()
	if err := db.QueryRow(`SELECT data FROM object_data`).Scan(&v); err != nil {
		return err.Error()
	}
	return v
}

func (r addonRig) sync(dev string) {
	e, m := r.a, r.ma
	if dev == "B" {
		e, m = r.b, r.mb
	}
	if o := e.SyncProfile(r.ctx, m); o.Err != nil || o.Conflict != nil {
		r.t.Fatalf("sync %s: %v %v", dev, o.Err, o.Conflict)
	}
}

// changeOnB makes a change on B that has nothing to do with the add-on.
func (r addonRig) changeOnB() {
	p := r.path("B", "prefs.js")
	b, _ := os.ReadFile(p)
	_ = os.WriteFile(p, []byte(strings.Replace(string(b), `"orig"`, `"changed-on-B"`, 1)), 0o600)
	r.sync("B")
}

func newAddonRig(t *testing.T) addonRig {
	r := addonRig{newStickRig(t), t}
	for _, dev := range []string{"A", "B"} {
		m := r.ma
		if dev == "B" {
			m = r.mb
		}
		writePrefs(t, m, `"k", "orig"`, `"extensions.webextensions.uuids", "{\"`+addonID+`\":\"`+addonUUID[dev]+`\"}"`)
		wrPW(t, m.Path, "extensions/"+addonID+".xpi", "XPI")
		wrPW(t, m.Path, "extensions.json", `{"schemaVersion":37,"addons":[{"id":"`+addonID+`","location":"app-profile","version":"1.0","active":true}]}`)
	}
	r.save("A", "v1", 1)
	wrPW(t, r.ma.Path, "storage/default/moz-extension+++"+addonUUID["A"]+"/idb/1.files/1", "blob")
	r.sync("A")
	r.sync("B")
	r.sync("A")
	return r
}

// A database with a lost blob file still saves its other values: a change elsewhere must not set it back.
func TestIncompleteDatabaseKeepsItsNewerValues(t *testing.T) {
	r := newAddonRig(t)
	r.save("A", "edited-on-A", 1, 2) // file 2 is not there
	r.sync("A")
	r.changeOnB()
	r.sync("A")
	if got := r.saved("A"); got != "edited-on-A" {
		t.Fatalf("A lost what it saved: %q", got)
	}
}

// A blob over the size limit is healthy: nothing sets its database back or moves its file.
func TestLargeBlobKeepsItsDatabase(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_MAX_FILE_BYTES", "100000")
	r := newAddonRig(t)
	r.save("A", "edited-on-A", 1, 2)
	big := "storage/default/moz-extension+++" + addonUUID["A"] + "/idb/1.files/2"
	wrPW(t, r.ma.Path, big, strings.Repeat("x", 200000))
	r.sync("A")
	r.changeOnB()
	r.sync("A")
	if got := r.saved("A"); got != "edited-on-A" {
		t.Fatalf("A lost what it saved: %q", got)
	}
	if len(rdPW(r.ma.Path, big)) != 200000 {
		t.Fatal("the large file is gone")
	}
}

// B carried A's rules without writing them (0.11.0-b.7). Its own old file is no newer change: the newest file wins,
// with a listed conflict. A missing file is no deletion, and the next pull writes it.
func TestRulesNeverReceived(t *testing.T) {
	for _, own := range []bool{true, false} {
		t.Run(fmt.Sprint("own file: ", own), func(t *testing.T) {
			r := newAddonRig(t)
			wrPW(t, r.ma.Path, r.rules("A"), rulesText("newer on A"))
			r.sync("A")
			r.sync("B")
			// what b.7 leaves behind: the entry is in B's base, but B never had the file
			if err := r.b.St.ClearHadRules(r.mb.Key(), "common"); err != nil {
				t.Fatal(err)
			}
			_ = os.Remove(r.path("B", r.rules("B")))
			if own {
				wrPW(t, r.mb.Path, r.rules("B"), rulesText("old of B"))
				old := time.Now().Add(-48 * time.Hour)
				_ = os.Chtimes(r.path("B", r.rules("B")), old, old)
			}
			r.sync("B")
			r.sync("A")
			if got := rdPW(r.ma.Path, r.rules("A")); got != rulesText("newer on A") {
				t.Fatalf("A's rules were replaced: %q", got)
			}
			if !own {
				r.changeOnA()
				r.sync("B")
			}
			if got := rdPW(r.mb.Path, r.rules("B")); got != rulesText("newer on A") {
				t.Fatalf("B holds %q", got)
			}
			_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
			if err != nil {
				t.Fatal(err)
			}
			if own != (len(man.Conflicts) == 1) {
				t.Fatalf("conflicts: %+v", man.Conflicts)
			}
		})
	}
}

func (r addonRig) changeOnA() {
	p := r.path("A", "prefs.js")
	b, _ := os.ReadFile(p)
	_ = os.WriteFile(p, []byte(strings.Replace(string(b), `"orig"`, `"changed-on-A"`, 1)), 0o600)
	r.sync("A")
}

// rulesText is a rule store whose one rule is name (mozLz4 with the JSON stored as literals).
func rulesText(name string) string {
	js := `{"staticRulesets":[],"dynamicRuleset":["` + name + `"]}`
	b := []byte{'m', 'o', 'z', 'L', 'z', '4', '0', 0, byte(len(js)), 0, 0, 0, 0xf0, byte(len(js) - 15)}
	return string(b) + js
}

// Rules leave with their add-on, everywhere, and do not come back with a new install.
func TestRulesLeaveWithTheAddon(t *testing.T) {
	r := newAddonRig(t)
	wrPW(t, r.ma.Path, r.rules("A"), rulesText("old rules"))
	r.sync("A")
	r.sync("B")
	if rdPW(r.mb.Path, r.rules("B")) == "" {
		t.Fatal("B did not get the rules")
	}
	_ = os.Remove(r.path("A", r.rules("A")))
	_ = os.RemoveAll(r.path("A", "storage"))
	_ = os.Remove(r.path("A", "extensions/"+addonID+".xpi"))
	wrPW(t, r.ma.Path, "extensions.json", `{"schemaVersion":37,"addons":[]}`)
	r.sync("A")
	r.sync("B")
	if got := rdPW(r.mb.Path, r.rules("B")); got != "" {
		t.Fatalf("the removed add-on's rules stay on B: %q", got)
	}
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := man.Files["extension-dnr/"+addonID+".json.lz4"]; ok {
		t.Fatal("the rules are still in the snapshot")
	}
}

// A change of only the rules is seen although the folder is not walked.
func TestRulesAloneAreAChange(t *testing.T) {
	r := newAddonRig(t)
	wrPW(t, r.ma.Path, r.rules("A"), rulesText("one"))
	r.sync("A")
	old := time.Now().Add(-time.Hour)
	_ = filepath.Walk(r.ma.Path, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			_ = os.Chtimes(p, old, old)
		}
		return nil
	})
	r.sync("A")
	r.sync("A")
	head := r.head()
	wrPW(t, r.ma.Path, r.rules("A"), rulesText("two"))
	r.sync("A")
	if r.head() == head {
		t.Fatal("not uploaded")
	}
}

// B had A's first rules, went back to 0.11.0-b.7 and up again: b.7 carried A's second rules without writing them. The
// first ones on B's disk are no newer change.
func TestRulesAfterARollback(t *testing.T) {
	r := newAddonRig(t)
	wrPW(t, r.ma.Path, r.rules("A"), rulesText("one"))
	r.sync("A")
	r.sync("B")
	had, err := r.b.St.HadRules(r.mb.Key(), "common")
	if err != nil || len(had) != 1 {
		t.Fatalf("B's record: %v %v", had, err)
	}
	wrPW(t, r.ma.Path, r.rules("A"), rulesText("two"))
	r.sync("A")
	r.sync("B")
	// what b.7 leaves behind: the base names "two", the record and the file are those of "one"
	if err := r.b.St.SetHadRules(r.mb.Key(), "common", had); err != nil {
		t.Fatal(err)
	}
	wrPW(t, r.mb.Path, r.rules("B"), rulesText("one"))
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(r.path("B", r.rules("B")), old, old)
	r.sync("B")
	r.sync("A")
	for dev, m := range map[string]string{"A": r.ma.Path, "B": r.mb.Path} {
		if got := rdPW(m, r.rules(dev)); got != rulesText("two") {
			t.Errorf("%s holds %q", dev, got)
		}
	}
}
