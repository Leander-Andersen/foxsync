package engine

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/policy"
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

// asOld runs fn like an agent from before the exclusion, holding the given policy.
func asOld(e *Engine, pol *policy.Policy, fn func()) {
	restore := policy.SetPasswordManagersForTest(nil)
	defer restore()
	cur := e.Pol
	e.Pol = pol
	defer func() { e.Pol = cur }()
	fn()
}

// policyWithoutPW is the built-in policy as it was before the password manager rules.
func policyWithoutPW(t *testing.T) *policy.Policy {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(policy.EmbeddedBytes(), &doc); err != nil {
		t.Fatal(err)
	}
	var keep []any
	for _, r := range doc["rules"].([]any) {
		if c, _ := r.(map[string]any)["comment"].(string); strings.HasPrefix(c, "password manager data") {
			continue
		}
		keep = append(keep, r)
	}
	doc["rules"] = keep
	b, _ := json.Marshal(doc)
	p, err := policy.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (r *pwRig) sync(e *Engine, m state.Mapping) {
	r.t.Helper()
	if out := e.SyncProfile(r.stick.ctx, m); out.Err != nil {
		r.t.Fatal(out.Err)
	}
}

// headHasPW says whether the server's common head, read as an old agent reads it, references password manager data.
func (r *pwRig) headHasPW() bool {
	r.t.Helper()
	defer policy.SetPasswordManagersForTest(nil)()
	_, _, man, err := r.stick.a.LoadHeadManifest(r.stick.ctx, r.stick.ma.LogicalID, "common", r.stick.head())
	if err != nil {
		r.t.Fatal(err)
	}
	for p := range man.Files {
		if strings.HasPrefix(p, "browser-extension-data/"+pwID) {
			return true
		}
	}
	rec := man.Extensions[pwID]
	return rec != nil && len(rec.Storage) > 0
}

// newOldRig: two computers that synced with the old behaviour, so the head holds A's password manager data, and each
// computer then has its own bytes again (as if signed in there).
func newOldRig(t *testing.T) *pwRig {
	t.Helper()
	r := &pwRig{t: t, stick: newStickRig(t)}
	s, old := r.stick, policyWithoutPW(t)
	asOld(s.a, old, func() {
		installPW(t, s.ma, pwUUID["A"], "a1", "SECRET-A0")
		r.sync(s.a, s.ma)
	})
	asOld(s.b, old, func() {
		installPW(t, s.mb, pwUUID["B"], "orig", "SECRET-B0")
		r.sync(s.b, s.mb)
		r.sync(s.a, s.ma)
	})
	asOld(s.a, old, func() { setPWPref(t, s.ma, "a2"); r.sync(s.a, s.ma) })
	asOld(s.b, old, func() { r.sync(s.b, s.mb) })
	writePWData(t, s.ma, pwUUID["A"], "SECRET-A")
	writePWData(t, s.mb, pwUUID["B"], "SECRET-B")
	asOld(s.a, old, func() { r.sync(s.a, s.ma) })
	asOld(s.b, old, func() { r.sync(s.b, s.mb) })
	// the last old round leaves one shared copy in the head and on disk; give each computer its own again
	writePWData(t, s.ma, pwUUID["A"], "SECRET-A")
	writePWData(t, s.mb, pwUUID["B"], "SECRET-B")
	if !r.headHasPW() {
		t.Fatal("setup: the old head holds no password manager data")
	}
	return r
}

func (r *pwRig) checkBoth(step string) {
	r.t.Helper()
	checkPWData(r.t, step+" (A)", r.stick.ma, pwUUID["A"], "SECRET-A")
	checkPWData(r.t, step+" (B)", r.stick.mb, pwUUID["B"], "SECRET-B")
}

func TestPasswordManagerUpgradeKeepsDataAndCommitsNothing(t *testing.T) {
	r := newOldRig(t)
	s := r.stick
	// settle what is left of the old rounds, then nothing may be committed just to remove the entries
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
	// the next real change leaves the entries out; the other computer applies that head
	setPWPref(t, s.ma, "a3")
	wrPW(t, s.ma.Path, "storage/default/moz-extension+++0000beef-"+pwUUID["A"][9:]+"/idb/1x.sqlite", "OTHER changed")
	r.sync(s.a, s.ma)
	if r.headHasPW() {
		t.Error("the new head still references password manager data")
	}
	r.sync(s.b, s.mb)
	if diskK(t, s.mb) != "a3" {
		t.Errorf("B did not apply the head: k=%q", diskK(t, s.mb))
	}
	r.checkBoth("head without the entries")
	if got := rdPW(s.mb.Path, "storage/default/moz-extension+++0000beef-"+pwUUID["B"][9:]+"/idb/1x.sqlite"); got != "OTHER changed" {
		t.Errorf("another add-on's storage no longer syncs: %q", got)
	}
	for _, id := range []string{pwID, otherID} {
		if rdPW(s.mb.Path, "extensions/"+id+".xpi") == "" {
			t.Errorf("add-on %s missing", id)
		}
	}
}

func TestPasswordManagerOldSnapshotsNeverWritten(t *testing.T) {
	r := newOldRig(t)
	s := r.stick
	oldHead := s.head()
	setPWPref(t, s.ma, "a3")
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)

	if _, err := s.a.MakeCurrent(s.ctx, s.ma.LogicalID, "common", oldHead); err != nil {
		t.Fatal(err)
	}
	if r.headHasPW() {
		t.Error("make current brought the data back into the head")
	}
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	r.checkBoth("make current")

	if _, err := s.b.RestoreProfile(s.ctx, s.mb, RestoreOpts{Snapshot: oldHead}); err != nil {
		t.Fatal(err)
	}
	r.checkBoth("restore of an old snapshot")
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

// Old and new agents on one synced profile: no flapping, no conflicts on the new one, and nothing of the data is deleted
// on either (an old agent with or without the new policy).
func TestPasswordManagerMixedAgents(t *testing.T) {
	for _, name := range []string{"old-agent-old-policy", "old-agent-new-policy"} {
		t.Run(name, func(t *testing.T) {
			r := newOldRig(t)
			s := r.stick
			withPolicy := name == "old-agent-new-policy"
			pol := policyWithoutPW(t)
			// the old computer is settled: what it holds is what it last synced
			asOld(s.b, pol, func() { r.sync(s.b, s.mb); r.sync(s.b, s.mb) })
			if withPolicy {
				pol = policy.Embedded()
				asOld(s.b, pol, func() { r.sync(s.b, s.mb) })
			}
			ownB := map[string]string{}
			for _, rel := range pwData(pwUUID["B"]) {
				ownB[rel] = rdPW(s.mb.Path, rel)
				if ownB[rel] == "" {
					t.Fatalf("setup: %s is empty", rel)
				}
			}
			dbB := pwData(pwUUID["B"])[0]
			if !withPolicy {
				// Known limit (DESIGN section 61): without the policy's file rule an old agent removes the old-style folder
				// when it applies a head that no longer lists it. Only the policy can prevent that.
				delete(ownB, "browser-extension-data/"+pwID+"/storage.js")
			}
			check := func(step string) {
				t.Helper()
				for rel, want := range ownB {
					if got := rdPW(s.mb.Path, rel); got != want {
						t.Errorf("%s: old computer's %s = %q, want %q", step, rel, got, want)
					}
				}
				checkPWData(t, step+" (new computer)", s.ma, pwUUID["A"], "SECRET-A")
			}
			for i := 0; i < 3; i++ {
				v := string(rune('0' + i))
				setPWPref(t, s.ma, "new"+v)
				r.sync(s.a, s.ma)
				asOld(s.b, pol, func() { r.sync(s.b, s.mb) })
				check("round " + v + ", old applies")
				if withPolicy { // the running add-on writes its database
					ownB[dbB] = "SECRET-B written " + v
					wrPW(t, s.mb.Path, dbB, ownB[dbB])
				}
				asOld(s.b, pol, func() { setPWPref(t, s.mb, "old"+v); r.sync(s.b, s.mb) })
				r.sync(s.a, s.ma)
				check("round " + v)
				if diskK(t, s.ma) != "old"+v {
					t.Errorf("round %s: the new computer did not get the old one's change", v)
				}
				if n := len(s.open(t, s.a)); n != 0 {
					t.Fatalf("round %s: the new agent lists %d conflicts", v, n)
				}
			}
			for i := 0; i < 2; i++ {
				r.sync(s.a, s.ma)
				asOld(s.b, pol, func() { r.sync(s.b, s.mb) })
			}
			head := s.head()
			for i := 0; i < 4; i++ {
				r.sync(s.a, s.ma)
				asOld(s.b, pol, func() { r.sync(s.b, s.mb) })
			}
			if s.head() != head {
				t.Error("quiet rounds keep committing: the agents alternate")
			}
			check("quiet")
		})
	}
}

// Two old agents left an open conflict about the database: the new agent does not list it and its next commit drops it.
func TestPasswordManagerOpenConflictsDisappear(t *testing.T) {
	r := newOldRig(t)
	s, old := r.stick, policyWithoutPW(t)
	release := holdProfileOpen(t, s.mb.Path)
	asOld(s.a, old, func() {
		writePWData(t, s.ma, pwUUID["A"], "SECRET-A1")
		r.sync(s.a, s.ma)
	})
	asOld(s.b, old, func() {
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
	writePWData(t, s.ma, pwUUID["A"], "SECRET-A")
	writePWData(t, s.mb, pwUUID["B"], "SECRET-B")
	setPWPref(t, s.ma, "after")
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	r.checkBoth("after the conflict")
	defer policy.SetPasswordManagersForTest(nil)()
	if got := s.open(t, s.a); len(got) != 0 {
		t.Errorf("the head still lists them: %+v", got)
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
