package engine

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/fsutil"
	"foxsync/internal/merge"
	"foxsync/internal/state"
)

func ctDocOf(last int, pairs ...string) string {
	var ids []string
	for _, p := range pairs {
		n, name, _ := strings.Cut(p, ":")
		ids = append(ids, `{"userContextId":`+n+`,"name":"`+name+`","tag":"`+name+`"}`)
	}
	return fmt.Sprintf(`{"version":5,"lastUserContextId":%d,"identities":[%s]}`, last, strings.Join(ids, ","))
}

type ctWorld struct {
	t   *testing.T
	srv *memServer
	d   []*fzDev
}

func newCtWorld(t *testing.T, n int) *ctWorld {
	mk, _ := crypt.NewMasterKey()
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		t.Fatal(err)
	}
	w := &ctWorld{t: t, srv: &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}}
	srv := httptest.NewServer(w.srv.handler(t))
	t.Cleanup(srv.Close)
	for i := range n {
		e, m := newDevice(t, srv, keys, fzDev2Name(i))
		d := &fzDev{e: e, m: m}
		ctCookies(t, d, `CREATE TABLE moz_cookies (id INTEGER PRIMARY KEY, originAttributes TEXT, name TEXT, value TEXT)`)
		writePrefs(t, m, `user_pref("a.b", "c");`)
		w.d = append(w.d, d)
	}
	return w
}

// put writes the list as the browser does: its counter never goes down.
func (w *ctWorld) put(i int, doc string) {
	if old := diskContainers(w.d[i].m.Path); old != nil {
		if d, err := merge.ParseContainers([]byte(doc)); err == nil && d.Raise(old.Ceiling()) {
			doc = string(d.Marshal())
		}
	}
	w.reset(i, doc)
}

// reset writes the list as it is: a browser that started over, or a file put there.
func (w *ctWorld) reset(i int, doc string) {
	if err := os.WriteFile(filepath.Join(w.d[i].m.Path, "containers.json"), []byte(doc), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// login puts a cookie tagged with the container's name under number id.
func (w *ctWorld) login(i, id int, tag string) {
	ctCookies(w.t, w.d[i], `INSERT INTO moz_cookies (originAttributes, name, value) VALUES (?,?,?)`, fmt.Sprintf("^userContextId=%d", id), tag, tag)
}

func (w *ctWorld) sync(who ...int) {
	w.t.Helper()
	for _, i := range who {
		if o := w.d[i].e.SyncProfile(context.Background(), w.d[i].m); o.Err != nil || o.Conflict != nil {
			w.t.Fatal(o.Err, o.Conflict)
		}
	}
}

func (w *ctWorld) head() string { return w.srv.heads[w.d[0].m.LogicalID+"/common"] }

// names is "number:name" of computer i in number order.
func (w *ctWorld) names(i int) string {
	doc, _ := ctRead(w.t, w.d[i])
	var out []string
	for _, c := range doc.Identities {
		out = append(out, fmt.Sprintf("%d:%s", c.ID, c.Name))
	}
	return strings.Join(out, " ")
}

// sound: every cookie of computer i is under the container with its tag, and every container of want is there.
func (w *ctWorld) sound(i int, want ...string) {
	w.t.Helper()
	doc, _ := ctRead(w.t, w.d[i])
	at, have := map[string]string{}, []string{}
	for _, c := range doc.Identities {
		at[fmt.Sprintf("^userContextId=%d %s", c.ID, c.Tag)] = c.Tag
		have = append(have, c.Name)
	}
	for k, tag := range ctCookies(w.t, w.d[i], "") {
		if at[k] != tag {
			w.t.Errorf("computer %s: the data of %s (%s) is not in its container: %s", fzDev2Name(i), tag, k, w.names(i))
		}
	}
	slices.Sort(have)
	slices.Sort(want)
	if !slices.Equal(have, want) {
		w.t.Errorf("computer %s has containers %v, want %v", fzDev2Name(i), have, want)
	}
}

func (w *ctWorld) restore(i int, sid string) {
	w.t.Helper()
	if _, err := w.d[i].e.RestoreProfile(context.Background(), w.d[i].m, RestoreOpts{Snapshot: sid}); err != nil {
		w.t.Fatal(err)
	}
}

// two computers that each make a container under the number 6
func ctTwo(t *testing.T) *ctWorld {
	w := newCtWorld(t, 2)
	for i, n := range []string{"Shop", "Work"} {
		w.put(i, ctDocOf(6, "6:"+n))
		w.login(i, 6, n)
	}
	return w
}

// A computer joins with a container of its own under the number the synced profile uses for another one. Its cookies
// stay under its own number, also when its cookie database cannot be read.
func TestContainersAtTheFirstLink(t *testing.T) {
	for _, c := range []struct {
		intent string
		spoil  bool
	}{{state.TransferAdopt, false}, {state.TransferMerge, false}, {state.TransferAdopt, true}} {
		t.Run(fmt.Sprint(c.intent, c.spoil), func(t *testing.T) {
			w := ctTwo(t)
			w.sync(0)
			b := w.d[1]
			cookies := filepath.Join(b.m.Path, "cookies.sqlite")
			if c.spoil {
				if err := os.WriteFile(cookies, []byte("not a database"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			was, _ := os.ReadFile(cookies)
			if _, err := b.e.FirstTransfer(context.Background(), b.m, c.intent); err != nil {
				t.Fatal(err)
			}
			w.sync(1, 1, 0, 1)
			if now, _ := os.ReadFile(cookies); string(now) != string(was) {
				t.Error("the cookie database changed")
			}
			if got := w.names(1); got != "6:Work 8:Shop" && got != "6:Work 9:Shop" && got != "6:Work 7:Shop" {
				t.Errorf("B: %s", got)
			}
			if got := w.names(0); !strings.HasPrefix(got, "6:Shop ") {
				t.Errorf("A: %s", got)
			}
			w.sound(0, "Shop", "Work")
			if !c.spoil {
				w.sound(1, "Shop", "Work")
			}
		})
	}
}

// A restore that fails after containers.json was written loses no container of this computer.
func TestContainersKeptWhenARestoreFails(t *testing.T) {
	w := ctTwo(t)
	chrome := filepath.Join(w.d[0].m.Path, "chrome")
	_ = os.MkdirAll(chrome, 0o700)
	_ = os.WriteFile(filepath.Join(chrome, "userChrome.css"), []byte("x{}"), 0o600)
	w.sync(0)
	b := w.d[1]
	// chrome/ is a file on B, so the apply cannot write it
	if err := os.WriteFile(filepath.Join(b.m.Path, "chrome"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.RestoreProfile(context.Background(), b.m, RestoreOpts{}); err == nil {
		t.Fatal("the restore did not fail")
	}
	w.sound(1, "Shop", "Work")
	_ = os.Remove(filepath.Join(b.m.Path, "chrome"))
	w.restore(1, "")
	w.sync(1, 0, 1)
	w.sound(1, "Shop", "Work")
	w.sound(0, "Shop", "Work")
}

// A snapshot from before containers is restored: the file stays, and nothing is forgotten about the numbers.
func TestContainersOldSnapshotWithoutContainers(t *testing.T) {
	w := newCtWorld(t, 2)
	chrome := filepath.Join(w.d[0].m.Path, "chrome")
	_ = os.MkdirAll(chrome, 0o700)
	_ = os.WriteFile(filepath.Join(chrome, "userChrome.css"), []byte("x{}"), 0o600)
	w.sync(0)
	old := w.head()
	w.restore(1, "")
	for i, n := range []string{"Shop", "Work"} {
		w.put(i, ctDocOf(6, "6:"+n))
		w.login(i, 6, n)
	}
	w.sync(0)
	release := holdProfileOpen(t, w.d[1].m.Path)
	w.sync(1)
	release()
	w.restore(1, old)
	w.sound(1, "Work")
	w.restore(1, w.head())
	w.sync(1, 0, 1)
	w.sound(1, "Shop", "Work")
	w.sound(0, "Shop", "Work")
}

// "Use this computer's copy" does not give one container the other's name.
func TestContainersUseLocal(t *testing.T) {
	w := newCtWorld(t, 2)
	for i := range w.d {
		w.put(i, ctDocOf(5, "1:Home"))
	}
	w.sync(0)
	w.restore(1, "")
	for i, n := range []string{"Shop", "Work"} {
		w.put(i, ctDocOf(6, "1:Home", "6:"+n))
		w.login(i, 6, n)
	}
	w.sync(0)
	if _, err := w.d[1].e.UseLocal(context.Background(), w.d[1].m.LogicalID); err != nil {
		t.Fatal(err)
	}
	w.sync(0, 1, 0)
	w.sound(1, "Home", "Work")
	// the owner's copy lacks Shop, so A no longer lists it; its number is not given to Work there
	if got := w.names(0); strings.Contains(got, "6:Work") || !strings.Contains(got, ":Work") {
		t.Errorf("A: %s", got)
	}
}

// An older version of containers.json does not lower the number Firefox gives out next.
func TestContainersOldCounter(t *testing.T) {
	w := newCtWorld(t, 1)
	w.put(0, ctDocOf(6, "6:Work"))
	w.sync(0)
	old := w.head()
	w.put(0, ctDocOf(7, "6:Work", "7:Bank"))
	w.login(0, 7, "Bank")
	w.sync(0)
	w.restore(0, old)
	if doc, _ := ctRead(t, w.d[0]); doc.Last < 7 {
		t.Errorf("lastUserContextId %d: the next container would open with Bank's logins", doc.Last)
	}
	w.sync(0, 0)
	if doc, _ := ctRead(t, w.d[0]); doc.Last < 7 {
		t.Errorf("lastUserContextId %d after the sync", doc.Last)
	}
}

// The record of the numbers is lost: it is rebuilt from the names.
func TestContainersLostRecord(t *testing.T) {
	w := ctTwo(t)
	w.sync(0)
	w.restore(1, "")
	w.sync(1, 0, 1)
	before := []string{w.names(0), w.names(1)}
	w.d[1].e.St.DropFoldedAll(w.d[1].m.Key())
	w.sync(1, 0, 1, 0)
	if after := []string{w.names(0), w.names(1)}; !slices.Equal(before, after) {
		t.Errorf("before %v, after %v", before, after)
	}
	// and lost together with a rename: both stay, the data stays with its container
	w.d[1].e.St.DropFoldedAll(w.d[1].m.Key())
	doc, raw := ctRead(t, w.d[1])
	for i := range doc.Identities {
		if doc.Identities[i].Name == "Work" {
			raw["identities"].([]any)[i].(map[string]any)["name"] = "Job"
		}
	}
	ctWrite(t, w.d[1], raw)
	w.sync(1, 0, 1, 0)
	w.sound(0, "Job", "Shop", "Work")
	w.sound(1, "Job", "Shop", "Work")
}

func ctExec(t *testing.T, path string, queries ...string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(path, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var out []string
	for _, q := range queries {
		rows, err := db.Query(q)
		if err != nil {
			t.Fatal(q, err)
		}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			out = append(out, v)
		}
		rows.Close()
	}
	slices.Sort(out)
	return out
}

// Permissions, history visits and add-on storage follow their container from one computer's number to the other's.
func TestContainersNumbersInOtherFiles(t *testing.T) {
	w := ctTwo(t)
	const uid = "11111111-2222-3333-4444-555555555555"
	meta := func(sfx string) []byte {
		b := make([]byte, 17)
		for _, s := range []string{sfx, "moz-extension://" + uid, "moz-extension://" + uid} {
			b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
			b = append(b, s...)
		}
		return b
	}
	for i, n := range []string{"Shop", "Work"} {
		p := w.d[i].m.Path
		ctExec(t, filepath.Join(p, "permissions.sqlite"), `CREATE TABLE moz_perms (id INTEGER PRIMARY KEY, origin TEXT, type TEXT)`,
			`INSERT INTO moz_perms (origin,type) VALUES ('https://example.org^userContextId=6','`+n+`')`,
			`CREATE TABLE moz_origin_interactions (origin TEXT PRIMARY KEY)`, `INSERT INTO moz_origin_interactions VALUES ('https://example.org^userContextId=6')`)
		dir := filepath.Join(p, "storage", "default", "moz-extension+++"+uid+"^userContextId=6")
		_ = os.MkdirAll(filepath.Join(dir, "idb"), 0o700)
		_ = os.WriteFile(filepath.Join(dir, ".metadata-v2"), meta("^userContextId=6"), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "idb", n+".files"), []byte(n), 0o600)
		writePrefs(t, w.d[i].m, `user_pref("extensions.webextensions.uuids", "{\"box@example.org\":\"`+uid+`\"}");`)
		_ = os.WriteFile(filepath.Join(p, "extensions.json"), []byte(`{"schemaVersion":37,"addons":[{"id":"box@example.org","type":"extension","location":"app-profile","active":true,"version":"1","userPermissions":{"permissions":["contextualIdentities"]}}]}`), 0o600)
		_ = os.MkdirAll(filepath.Join(p, "extensions"), 0o700)
		_ = os.WriteFile(filepath.Join(p, "extensions", "box@example.org.xpi"), []byte("xpi"), 0o600)
	}
	w.sync(0)
	b := w.d[1]
	if _, err := b.e.FirstTransfer(context.Background(), b.m, state.TransferMerge); err != nil {
		t.Fatal(err)
	}
	w.sync(1, 0, 1, 0)
	for i := range w.d {
		p := w.d[i].m.Path
		doc, _ := ctRead(t, w.d[i])
		num := map[string]int64{}
		for _, c := range doc.Identities {
			num[c.Name] = c.ID
		}
		got := ctExec(t, filepath.Join(p, "permissions.sqlite"), `SELECT origin || ' ' || type FROM moz_perms`)
		for _, o := range ctExec(t, filepath.Join(p, "permissions.sqlite"), `SELECT origin FROM moz_origin_interactions`) {
			if len(got) > 0 && !slices.ContainsFunc(got, func(g string) bool { return strings.HasPrefix(g, o+" ") }) {
				t.Errorf("interaction of %s is not under its container: %v", o, got)
			}
		}
		want := []string{
			fmt.Sprintf("https://example.org^userContextId=%d Shop", num["Shop"]),
			fmt.Sprintf("https://example.org^userContextId=%d Work", num["Work"])}
		slices.Sort(want)
		// permissions.sqlite is one side's file as a whole: what it holds is under the right number
		for _, l := range got {
			if !slices.Contains(want, l) {
				t.Errorf("computer %d: permission %s, numbers %v", i, l, num)
			}
		}
		for _, n := range []string{"Shop", "Work"} {
			dir := filepath.Join(p, "storage", "default", fmt.Sprintf("moz-extension+++%s^userContextId=%d", uid, num[n]))
			found, _ := filepath.Glob(filepath.Join(p, "storage", "default", "*", "idb", n+".files"))
			for _, f := range found {
				if filepath.Dir(filepath.Dir(f)) != dir {
					t.Errorf("computer %d: the storage of %s is in %s, the container is %d", i, n, f, num[n])
				}
			}
		}
	}
	// add-ons that keep numbers of their own: one line, on the computer whose numbers differ, not a failed file
	got := b.e.SkippedRecorded(b.m)
	if len(got) != 1 || !isContainerNotice(got[0]) {
		t.Errorf("notice on B: %q", got)
	}
	if fresh, gone := SkippedChanges(mustPush(t, b)); len(fresh)+len(gone) != 0 {
		t.Errorf("the notice is logged again: %q %q", fresh, gone)
	}
	if got := w.d[0].e.SkippedRecorded(w.d[0].m); len(got) != 0 {
		t.Errorf("notice on A, whose numbers are the synced ones: %q", got)
	}
}

func mustPush(t *testing.T, d *fzDev) []LayerResult {
	_ = os.WriteFile(filepath.Join(d.m.Path, "user.js"), []byte("// x\n"), 0o600)
	res, err := d.e.PushProfile(context.Background(), d.m)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// What one computer keeps under a container's number arrives under the other computer's number for it, and back.
func TestContainersNumbersTranslatedBothWays(t *testing.T) {
	w := ctTwo(t)
	perms := func(i int) string { return filepath.Join(w.d[i].m.Path, "permissions.sqlite") }
	places := func(i int) string { return filepath.Join(w.d[i].m.Path, "places.sqlite") }
	ctExec(t, perms(0), `CREATE TABLE moz_perms (id INTEGER PRIMARY KEY, origin TEXT, type TEXT)`,
		`INSERT INTO moz_perms (origin,type) VALUES ('https://example.org^userContextId=6','first')`)
	writePlaces(t, w.d[0].m, true)
	ctExec(t, places(0), `CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, userContextId INTEGER)`,
		`INSERT INTO moz_historyvisits (userContextId) VALUES (6)`)
	w.sync(0)
	if _, err := w.d[1].e.FirstTransfer(context.Background(), w.d[1].m, state.TransferAdopt); err != nil {
		t.Fatal(err)
	}
	doc, _ := ctRead(t, w.d[1])
	shop := int64(0)
	for _, c := range doc.Identities {
		if c.Name == "Shop" {
			shop = c.ID
		}
	}
	if shop == 6 || shop == 0 {
		t.Fatalf("B: %s", w.names(1))
	}
	want := fmt.Sprintf("https://example.org^userContextId=%d first", shop)
	if got := ctExec(t, perms(1), `SELECT origin || ' ' || type FROM moz_perms`); !slices.Equal(got, []string{want}) {
		t.Errorf("permissions on B: %q, want %q", got, want)
	}
	if got := ctExec(t, places(1), `SELECT userContextId FROM moz_historyvisits`); !slices.Equal(got, []string{fmt.Sprint(shop)}) {
		t.Errorf("visits on B: %q, Shop is %d", got, shop)
	}
	w.sync(1, 0, 1)
	w.settled() // under other numbers, what nobody changed is still what was synced
	ctExec(t, perms(1), fmt.Sprintf(`INSERT INTO moz_perms (origin,type) VALUES ('https://example.org^userContextId=%d','second')`, shop))
	w.sync(1, 0)
	got := ctExec(t, perms(0), `SELECT origin || ' ' || type FROM moz_perms`)
	if !slices.Equal(got, []string{"https://example.org^userContextId=6 first", "https://example.org^userContextId=6 second"}) {
		t.Errorf("permissions on A: %q", got)
	}
}

// "Make current" puts an old version on top; the number of the last container ever made stays.
func TestContainersMakeCurrentKeepsTheCounter(t *testing.T) {
	w := newCtWorld(t, 1)
	w.put(0, ctDocOf(6, "6:Work"))
	w.sync(0)
	old := w.head()
	w.put(0, ctDocOf(7, "6:Work", "7:Bank"))
	w.sync(0)
	if _, err := w.d[0].e.MakeCurrent(context.Background(), w.d[0].m.LogicalID, "common", old); err != nil {
		t.Fatal(err)
	}
	if w.head() == old {
		t.Fatal("nothing was put on top")
	}
	w.sync(0, 0)
	doc, _ := ctRead(t, w.d[0])
	if doc.Last < 7 {
		t.Errorf("lastUserContextId %d: the next container would open with Bank's logins", doc.Last)
	}
	if got := w.names(0); got != "6:Work" {
		t.Errorf("containers %s", got)
	}
}
