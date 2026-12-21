package engine

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Password manager data never syncs and is never deleted or overwritten (DESIGN section 61).

const (
	pwID    = "{446900e4-71c2-419f-a6a7-df9c091e268b}" // Bitwarden
	otherID = "other@example.org"
	pwDB    = "idb/3647222921wleabcEoxlt-eengsairo.sqlite"
)

var pwUUID = map[string]string{"A": "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa", "B": "bbbbbbbb-1111-4111-8111-bbbbbbbbbbbb", "C": "cccccccc-1111-4111-8111-cccccccccccc"}

type pwRig struct {
	t     *testing.T
	stick *stickRig
	early string
}

func wrPW(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func rdPW(dir, rel string) string {
	b, _ := os.ReadFile(filepath.Join(dir, rel))
	return string(b)
}

// pwData are the profile-relative paths of the password manager's data with the storage UUID u.
func pwData(u string) []string {
	origin := "storage/default/moz-extension+++" + u + "^userContextId=4294967295/"
	return []string{origin + pwDB, origin + "ls/data.sqlite", origin + ".metadata-v2", "browser-extension-data/" + pwID + "/storage.js"}
}

func writePWData(t *testing.T, m state.Mapping, u, mark string) {
	t.Helper()
	for _, rel := range pwData(u) {
		wrPW(t, m.Path, rel, mark+" "+filepath.Base(rel))
	}
}

func checkPWData(t *testing.T, step string, m state.Mapping, u, mark string) {
	t.Helper()
	for _, rel := range pwData(u) {
		if got, want := rdPW(m.Path, rel), mark+" "+filepath.Base(rel); got != want {
			t.Errorf("%s: %s = %q, want %q", step, rel, got, want)
		}
	}
}

// installPW puts both add-ons into a profile: prefs.js (k and the UUIDs), extensions.json, the XPIs and the storage.
func installPW(t *testing.T, m state.Mapping, u, k, mark string) {
	t.Helper()
	uuids, _ := json.Marshal(map[string]string{pwID: u, otherID: "0000beef-" + u[9:]})
	q, _ := json.Marshal(string(uuids))
	writePrefs(t, m, `"k", "`+k+`"`, `"extensions.webextensions.uuids", `+string(q))
	var addons []string
	for _, id := range []string{pwID, otherID} {
		addons = append(addons, `{"id":"`+id+`","location":"app-profile","version":"1.0","active":true}`)
		wrPW(t, m.Path, "extensions/"+id+".xpi", "XPI "+id)
	}
	wrPW(t, m.Path, "extensions.json", `{"schemaVersion":37,"addons":[`+strings.Join(addons, ",")+`]}`)
	wrPW(t, m.Path, "storage/default/moz-extension+++0000beef-"+u[9:]+"/idb/1x.sqlite", "OTHER")
	writePWData(t, m, u, mark)
}

func setPWPref(t *testing.T, m state.Mapping, v string) {
	keepKSetPref(t, m, "k", v)
}

// asOld runs fn like an agent from before the exclusion. Good enough to make old heads and conflicts; how a real old
// agent reads the heads of this one is scripts/e2e-pwmanager.sh, with the old binary.
func asOld(fn func()) {
	defer policy.SetPasswordManagersForTest(nil)()
	fn()
}

func (r *pwRig) sync(e *Engine, m state.Mapping) {
	r.t.Helper()
	if out := e.SyncProfile(r.stick.ctx, m); out.Err != nil {
		r.t.Fatal(out.Err)
	}
}

// frozen is what a snapshot says about password manager data, on the wire: storage entries, old-style files, conflict
// entries and, for the shared database, the rows of the add-on. "" = nothing.
func (r *pwRig) frozen(sid string) string {
	r.t.Helper()
	defer policy.SetPasswordManagersForTest(nil)()
	_, raw, _, err := r.stick.a.LoadManifest(r.stick.ctx, r.stick.ma.LogicalID, "common", sid)
	if err != nil {
		r.t.Fatal(err)
	}
	var man snapshot.Manifest
	if err := json.Unmarshal(raw, &man); err != nil {
		r.t.Fatal(err)
	}
	out := map[string]any{}
	if rec := man.Extensions[pwID]; rec != nil && len(rec.Storage) > 0 {
		out["storage"] = rec.Storage
	}
	for p, f := range man.Files {
		if strings.HasPrefix(p, "browser-extension-data/"+pwID) {
			out[p] = f
		}
	}
	for _, c := range append(append([]snapshot.ConflictEntry{}, man.Conflicts...), man.Decided...) {
		if strings.Contains(c.Key, pwID) && !strings.HasSuffix(c.Key, ".xpi") {
			out["conflict "+c.Kind+" "+c.Key+" "+c.Kept+fmt.Sprint(c.At)] = c.Key
		}
	}
	if len(out) == 0 {
		return ""
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// newOldRig: two computers that synced with the old behaviour, so the head holds password manager data, and each
// computer then has its own bytes again (as if signed in there). early is an older snapshot with different data.
func newOldRig(t *testing.T) *pwRig {
	t.Helper()
	r := &pwRig{t: t, stick: newStickRig(t)}
	s := r.stick
	asOld(func() {
		installPW(t, s.ma, pwUUID["A"], "a1", "SECRET-A0")
		r.sync(s.a, s.ma)
		r.early = s.head()
		installPW(t, s.mb, pwUUID["B"], "orig", "SECRET-B0")
		r.sync(s.b, s.mb)
		r.sync(s.a, s.ma)
		setPWPref(t, s.ma, "a2")
		writePWData(t, s.ma, pwUUID["A"], "SECRET-A")
		r.sync(s.a, s.ma)
		r.sync(s.b, s.mb)
	})
	writePWData(t, s.mb, pwUUID["B"], "SECRET-B")
	if r.frozen(s.head()) == "" || r.frozen(s.head()) == r.frozen(r.early) {
		t.Fatal("setup: the old heads hold no or equal password manager data")
	}
	return r
}

func (r *pwRig) checkBoth(step string) {
	r.t.Helper()
	checkPWData(r.t, step+" (A)", r.stick.ma, pwUUID["A"], "SECRET-A")
	checkPWData(r.t, step+" (B)", r.stick.mb, pwUUID["B"], "SECRET-B")
}

// Commits of this agent repeat the head's password manager entries exactly: nothing is deleted or changed for an agent
// that still reads them, nothing of this computer's is added, and no commit happens because of them.
func TestPasswordManagerEntriesAreCarriedFrozen(t *testing.T) {
	r := newOldRig(t)
	s := r.stick
	want := r.frozen(s.head())
	same := func(step string) {
		t.Helper()
		if got := r.frozen(s.head()); got != want {
			t.Errorf("%s: the head's password manager entries changed:\n got  %s\n want %s", step, got, want)
		}
	}
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	r.sync(s.a, s.ma)
	head := s.head()
	for i := 0; i < 3; i++ {
		writePWData(t, s.ma, pwUUID["A"], "SECRET-A") // the add-on writes its own data all the time
		r.sync(s.a, s.ma)
		r.sync(s.b, s.mb)
	}
	if s.head() != head {
		t.Errorf("a change in password manager data only committed a snapshot")
	}
	r.checkBoth("upgrade")

	other := func(u string) string { return "storage/default/moz-extension+++0000beef-" + u[9:] + "/idb/1x.sqlite" }
	setPWPref(t, s.ma, "a3") // plain commit
	wrPW(t, s.ma.Path, other(pwUUID["A"]), "OTHER changed")
	r.sync(s.a, s.ma)
	same("plain commit")
	wrPW(t, s.mb.Path, other(pwUUID["B"]), "OTHER from B") // B is behind: merge
	setPWPref(t, s.mb, "b1")
	r.sync(s.b, s.mb)
	same("merge")
	r.sync(s.a, s.ma)
	r.checkBoth("after the merge")

	if _, err := s.a.MakeCurrent(s.ctx, s.ma.LogicalID, "common", r.early); err != nil {
		t.Fatal(err)
	}
	same("make current of an old snapshot")
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	r.checkBoth("make current")

	if _, err := s.b.RestoreProfile(s.ctx, s.mb, RestoreOpts{Snapshot: r.early}); err != nil {
		t.Fatal(err)
	}
	r.checkBoth("restore of an old snapshot")
	r.sync(s.b, s.mb)
	same("commit after a restore")

	// removing the add-on removes its storage entries, as before; the old storage folder stays listed, as before
	if err := os.Remove(filepath.Join(s.ma.Path, "extensions", pwID+".xpi")); err != nil {
		t.Fatal(err)
	}
	wrPW(t, s.ma.Path, "extensions.json", `{"schemaVersion":37,"addons":[{"id":"`+otherID+`","location":"app-profile","version":"1.0","active":true}]}`)
	r.sync(s.a, s.ma)
	r.sync(s.a, s.ma)
	got := r.frozen(s.head())
	if strings.Contains(got, `"storage":`) || !strings.Contains(got, `"browser-extension-data/`+pwID+`/storage.js":{`) {
		t.Errorf("after removing the add-on: %s", got)
	}
}

func TestPasswordManagerFirstTransfer(t *testing.T) {
	for _, intent := range []string{state.TransferAdopt, state.TransferMerge} {
		t.Run(intent, func(t *testing.T) {
			r := newOldRig(t)
			s := r.stick
			srv := httptest.NewServer(s.ms.handler(t))
			defer srv.Close()
			c, mc := newDevice(t, srv, s.a.Keys, "C")
			installPW(t, mc, pwUUID["C"], "orig", "SECRET-C")
			if _, err := c.FirstTransfer(s.ctx, mc, intent); err != nil {
				t.Fatal(err)
			}
			checkPWData(t, intent, mc, pwUUID["C"], "SECRET-C")
			// a computer with nothing gets the add-on and none of its data
			d, md := newDevice(t, srv, s.a.Keys, "D")
			if _, err := d.FirstTransfer(s.ctx, md, intent); err != nil {
				t.Fatal(err)
			}
			if rdPW(md.Path, "extensions/"+pwID+".xpi") == "" {
				t.Error("the add-on did not arrive")
			}
			_ = filepath.Walk(md.Path, func(p string, fi os.FileInfo, err error) error {
				if err == nil && !fi.IsDir() {
					if b, _ := os.ReadFile(p); strings.Contains(string(b), "SECRET-") {
						t.Errorf("password manager data arrived: %s", p)
					}
				}
				return nil
			})
		})
	}
}

// Two old agents left an open conflict about the database: this agent does not offer it, its commits keep the entry.
func TestPasswordManagerOpenConflictsDisappear(t *testing.T) {
	r := newOldRig(t)
	s := r.stick
	release := holdProfileOpen(t, s.mb.Path)
	asOld(func() {
		writePWData(t, s.ma, pwUUID["A"], "SECRET-A1")
		r.sync(s.a, s.ma)
		writePWData(t, s.mb, pwUUID["B"], "SECRET-B1")
		r.sync(s.b, s.mb)
		if len(s.open(t, s.b)) == 0 {
			t.Fatal("setup: no conflict between the old agents")
		}
	})
	release()
	if got := s.open(t, s.a); len(got) != 0 {
		t.Fatalf("the conflicts are still offered: %+v", got)
	}
	want := r.frozen(s.head())
	if !strings.Contains(want, "conflict ") {
		t.Fatal("setup: the head lists no conflict")
	}
	writePWData(t, s.ma, pwUUID["A"], "SECRET-A")
	writePWData(t, s.mb, pwUUID["B"], "SECRET-B")
	setPWPref(t, s.ma, "after")
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	r.checkBoth("after the conflict")
	if got := r.frozen(s.head()); got != want {
		t.Errorf("entries changed:\n got  %s\n want %s", got, want)
	}
	if got := s.open(t, s.a); len(got) != 0 {
		t.Errorf("offered again: %+v", got)
	}
}

// ---- the database all add-ons share ----

func syncDB(t *testing.T, path string, rows map[string]string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS storage_sync_data (ext_id TEXT NOT NULL PRIMARY KEY, data TEXT, sync_change_counter INTEGER NOT NULL DEFAULT 1)`,
		`CREATE TABLE IF NOT EXISTS storage_sync_mirror (guid TEXT NOT NULL PRIMARY KEY, ext_id TEXT, data TEXT)`,
		`PRAGMA user_version = 2`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for id, v := range rows {
		if _, err := db.Exec(`INSERT OR REPLACE INTO storage_sync_data (ext_id, data) VALUES (?, ?)`, id, v); err != nil {
			t.Fatal(err)
		}
	}
}

func syncRow(t *testing.T, path, id string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v string
	if err := db.QueryRow(`SELECT data FROM storage_sync_data WHERE ext_id = ?`, id).Scan(&v); err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	return v
}

func TestPasswordManagerRowsInSharedDatabase(t *testing.T) {
	s := newStickRig(t)
	r := &pwRig{t: t, stick: s}
	const f = "storage-sync-v2.sqlite"
	a, b := filepath.Join(s.ma.Path, f), filepath.Join(s.mb.Path, f)
	syncDB(t, a, map[string]string{pwID: "SECRET-A", otherID: "shared-1"})
	r.sync(s.a, s.ma)
	if _, err := s.b.RestoreProfile(s.ctx, s.mb, RestoreOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := syncRow(t, b, pwID); got != "" {
		t.Fatalf("B received the password manager row: %q", got)
	}
	syncDB(t, b, map[string]string{pwID: "SECRET-B"})
	r.sync(s.b, s.mb)
	r.sync(s.a, s.ma)
	check := func(step, shared string) {
		t.Helper()
		for p, want := range map[string]string{a: "SECRET-A", b: "SECRET-B"} {
			if got := syncRow(t, p, pwID); got != want {
				t.Errorf("%s: password manager row = %q, want %q", step, got, want)
			}
			if got := syncRow(t, p, otherID); got != shared {
				t.Errorf("%s: the other add-on's row = %q, want %q", step, got, shared)
			}
		}
		for id, blob := range s.ms.blobs {
			if pt, err := s.a.Keys.OpenBlob(id, blob); err == nil && strings.Contains(string(pt), "SECRET-") {
				t.Errorf("%s: a password manager row was uploaded", step)
			}
		}
	}
	syncDB(t, a, map[string]string{otherID: "shared-2"})
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	r.sync(s.a, s.ma)
	check("first", "shared-2")
	syncDB(t, b, map[string]string{otherID: "shared-3"})
	r.sync(s.b, s.mb)
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	check("second", "shared-3")
	head := s.ms.heads[s.ma.LogicalID+"/firefox"]
	for i := 0; i < 3; i++ {
		syncDB(t, a, map[string]string{pwID: "SECRET-A"}) // written again, only the password manager's row
		r.sync(s.a, s.ma)
		r.sync(s.b, s.mb)
	}
	if got := s.ms.heads[s.ma.LogicalID+"/firefox"]; got != head {
		t.Error("writing only the password manager's row committed a snapshot")
	}
	if n := len(s.open(t, s.a)); n != 0 {
		t.Errorf("%d conflicts", n)
	}
}

// A head written by an old agent has the add-on's rows inside the shared database: they stay in the head's database
// through new commits, and never reach a new computer's.
func TestPasswordManagerRowsOfAnOldHeadStay(t *testing.T) {
	s := newStickRig(t)
	const f = "storage-sync-v2.sqlite"
	a, b := filepath.Join(s.ma.Path, f), filepath.Join(s.mb.Path, f)
	r := &pwRig{t: t, stick: s}
	syncDB(t, a, map[string]string{pwID: "SECRET-OLD", otherID: "shared-1"})
	asOld(func() { r.sync(s.a, s.ma) })
	headRow := func(id string) string {
		t.Helper()
		defer policy.SetPasswordManagersForTest(nil)()
		_, raw, _, err := s.a.LoadHeadManifest(s.ctx, s.ma.LogicalID, "firefox", s.ms.heads[s.ma.LogicalID+"/firefox"])
		if err != nil {
			t.Fatal(err)
		}
		var man snapshot.Manifest
		if err := json.Unmarshal(raw, &man); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(t.TempDir(), "db")
		if err := writeEntryTo(p, man.Files[f], refGetter(s.a, s.ctx, nil)); err != nil {
			t.Fatal(err)
		}
		return syncRow(t, p, id)
	}
	if _, err := s.b.RestoreProfile(s.ctx, s.mb, RestoreOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := syncRow(t, b, pwID); got != "" {
		t.Fatalf("B received the row: %q", got)
	}
	head := s.ms.heads[s.ma.LogicalID+"/firefox"]
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	if s.ms.heads[s.ma.LogicalID+"/firefox"] != head {
		t.Error("upgrading committed a snapshot")
	}
	syncDB(t, b, map[string]string{otherID: "shared-2"})
	r.sync(s.b, s.mb)
	if got := headRow(pwID) + " " + headRow(otherID); got != "SECRET-OLD shared-2" {
		t.Errorf("head's database: %q", got)
	}
	r.sync(s.a, s.ma)
	if got := syncRow(t, a, pwID) + " " + syncRow(t, a, otherID); got != "SECRET-OLD shared-2" {
		t.Errorf("A: %q", got)
	}
	syncDB(t, a, map[string]string{otherID: "shared-3"})
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	if got := headRow(pwID) + " " + headRow(otherID); got != "SECRET-OLD shared-3" {
		t.Errorf("head's database: %q", got)
	}
	if got := syncRow(t, b, pwID) + "|" + syncRow(t, b, otherID); got != "|shared-3" {
		t.Errorf("B: %q", got)
	}
}
