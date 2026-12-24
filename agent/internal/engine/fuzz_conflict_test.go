package engine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/merge"
	"foxsync/internal/prefs"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Randomized conflict test. Three computers edit, open and close browsers, sync, lose races and answers, restart, restore,
// make versions current and resolve conflicts in a random order. An oracle tracks for every item who wrote which value
// having seen which other value, and reports:
//   false-conflict  a recorded conflict between two values of which one was made with knowledge of the other
//   lost            a value that is neither final, nor an ancestor of the final one, nor recorded as a conflict's loser
//   refused         a push that ended as "conflict, no common base", or an error nobody injected
//   idle-commit     a commit by a computer on which nothing was written since its last good sync
//   unquiet         commits, or different profiles, after everything was synced several times
//
// go test ./internal/engine -run TestFuzzConflicts                     a short run (CI)
// FOXSYNC_FUZZ_SEEDS=2000 FOXSYNC_FUZZ_STEPS=60 go test ...            a long run
// FOXSYNC_FUZZ_SEED=17 FOXSYNC_FUZZ_SHRINK=1 go test -v ...            shrink one seed and print the steps

type fzItem struct {
	name  string
	kind  string // pref file del-able, db, bookmark, container, addon, addon-db, addon-file
	layer string
	path  string // file kinds: path in the profile; else the key
	owner int    // only this computer ever edits it by hand; -1 = all do
}

const (
	fzExt  = "ext1@example.org"
	fzUUID = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
	fzGone = "-" // the value of an item that does not exist
	fzUdir = "storage/default/moz-extension+++" + fzUUID + "/"
)

var fzItems = func() []fzItem {
	var out []fzItem
	for o := -1; o < 3; o++ {
		s := "all"
		if o >= 0 {
			s = string(rune('a' + o))
		}
		n := o + 1
		out = append(out,
			fzItem{"pref-" + s, "pref", "common", "fz." + s, o},
			fzItem{"note-" + s, "file", "firefox", "notes/" + s + ".txt", o},
			fzItem{"css-" + s, "file", "common", "chrome/" + s + ".css", o},
			fzItem{"container-" + s, "container", "common", strconv.Itoa(6 + n), o},
			fzItem{"bookmark-" + s, "bookmark", "common", fmt.Sprintf("bmFuzz%06d", n), o},
			fzItem{"addon-" + s, "addon", "common", "foo" + s, o},
			fzItem{"addonfile-" + s, "addon-file", "common", "keep-" + s + ".json", o},
		)
	}
	return append(out,
		fzItem{"db-a", "db", "firefox", "storage-sync-v2.sqlite", 0},
		fzItem{"db-all", "db", "firefox", "content-prefs.sqlite", -1},
		fzItem{"addondb-b", "addon-db", "common", "idb/b.sqlite", 1},
	)
}()

func (it fzItem) disk() string {
	switch it.kind {
	case "addon-db", "addon-file":
		return fzUdir + it.path
	}
	return it.path
}

type fzOp struct {
	ID   int
	Kind string
	Dev  int
	Arg  int
	Arg2 int
}

func (o fzOp) String() string {
	d := string(rune('A' + o.Dev))
	switch o.Kind {
	case "edit", "delete", "grow":
		return fmt.Sprintf("%d:%s %s %s", o.ID, d, o.Kind, fzItems[o.Arg].name)
	case "sync", "open", "close", "restart", "uselocal", "lostanswer", "touch", "shrink":
		return fmt.Sprintf("%d:%s %s", o.ID, d, o.Kind)
	case "midedit":
		return fmt.Sprintf("%d:%s sync, editing %s meanwhile", o.ID, d, fzItems[o.Arg].name)
	case "race":
		return fmt.Sprintf("%d:%s sync, %c gets in first", o.ID, d, 'A'+o.Arg)
	case "midclose":
		return fmt.Sprintf("%d:%s sync, editing %s and closing the browser at request %d", o.ID, d, fzItems[o.Arg].name, 1+o.Arg2%12)
	}
	return fmt.Sprintf("%d:%s %s(%d,%d)", o.ID, d, o.Kind, o.Arg, o.Arg2)
}

func fzOps(seed int64, steps int) []fzOp {
	r := rand.New(rand.NewSource(seed))
	// every seed has its own mix: some computers rarely sync, some seeds have no owner actions or faults
	var weight [3]int
	for i := range weight {
		weight[i] = []int{1, 4, 8}[r.Intn(3)]
	}
	dev := func() int {
		n := r.Intn(weight[0] + weight[1] + weight[2])
		for i, w := range weight {
			if n < w {
				return i
			}
			n -= w
		}
		return 0
	}
	kinds := []string{"edit", "edit", "edit", "edit", "edit", "sync", "sync", "sync", "sync", "sync", "open", "open", "close", "close", "delete"}
	if r.Intn(2) == 0 {
		kinds = append(kinds, "race", "race", "midedit", "restart")
	}
	if r.Intn(3) == 0 {
		kinds = append(kinds, "lostanswer", "fail")
	}
	if r.Intn(2) == 0 {
		kinds = append(kinds, "midclose", "midclose")
	}
	if r.Intn(3) == 0 {
		kinds = append(kinds, "restore", "makecurrent", "uselocal")
	}
	if r.Intn(2) == 0 {
		kinds = append(kinds, "resolve")
	}
	if r.Intn(2) == 0 {
		kinds = append(kinds, "touch")
	}
	if r.Intn(2) == 0 {
		kinds = append(kinds, "grow", "grow", "shrink", "shrink")
	}
	var ops []fzOp
	for i := 0; i < steps; i++ {
		o := fzOp{ID: i + 1, Kind: kinds[r.Intn(len(kinds))], Dev: dev(), Arg: r.Intn(1 << 16), Arg2: r.Intn(1 << 16)}
		switch o.Kind {
		case "grow":
			var can []int
			for k, it := range fzItems {
				if (it.owner == -1 || it.owner == o.Dev) && (it.kind == "file" || it.kind == "addon-file") {
					can = append(can, k)
				}
			}
			o.Arg = can[r.Intn(len(can))]
		case "edit", "delete", "midedit", "midclose":
			var can []int
			for k, it := range fzItems {
				if (it.owner == -1 || it.owner == o.Dev) && (o.Kind != "delete" || it.kind == "file" || it.kind == "pref" || it.kind == "bookmark") {
					can = append(can, k)
				}
			}
			o.Arg = can[r.Intn(len(can))]
		case "race":
			o.Arg = (o.Dev + 1 + r.Intn(2)) % 3
		case "open":
			o.Arg = r.Intn(12) // 0: one database is held exclusively
		case "fail":
			o.Arg = 1 + r.Intn(14)
		}
		ops = append(ops, o)
	}
	return ops
}

// ---- the oracle: per item a graph of writes ----

type fzEvent struct {
	val     string
	parents []int
	by      string
}

// fzLink: the write "from" is not lost when the write "to" is known (see noChange). It does not order the two writes,
// so it has no say in whether a conflict is a false one.
type fzLink struct {
	item     string
	from, to int
}

type fzGraph struct{ ev map[string][]fzEvent } // item -> events, event 0 is the start value

func (g *fzGraph) add(item, val, by string, parents ...int) int {
	g.ev[item] = append(g.ev[item], fzEvent{val, append([]int(nil), parents...), by})
	return len(g.ev[item]) - 1
}

func (g *fzGraph) ancestors(item string, from ...int) map[int]bool {
	seen := map[int]bool{}
	todo := append([]int(nil), from...)
	for len(todo) > 0 {
		i := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if !seen[i] {
			seen[i] = true
			todo = append(todo, g.ev[item][i].parents...)
		}
	}
	return seen
}

func (g *fzGraph) withVal(item, val string) []int {
	var out []int
	for i := len(g.ev[item]) - 1; i >= 0; i-- { // newest first
		if g.ev[item][i].val == val {
			out = append(out, i)
		}
	}
	return out
}

// concurrent finds a pair of writes of the two values of which neither knew the other.
func (g *fzGraph) concurrent(item, a, b string) (int, int, bool) {
	for _, x := range g.withVal(item, a) {
		ax := g.ancestors(item, x)
		for _, y := range g.withVal(item, b) {
			if !ax[y] && !g.ancestors(item, y)[x] {
				return x, y, true
			}
		}
	}
	return 0, 0, false
}

// ---- the world ----

type fzDev struct {
	e       *Engine
	m       state.Mapping
	open    bool
	release func()
	dbs     map[string]*sql.DB // databases the running browser holds
	at      map[string]int     // item -> event on this disk
	dirty   bool               // something was written since the last good sync
	noise   bool               // ... or only rewritten with the same content
	locked  bool               // the running browser holds db-a exclusively: it is not sent before the browser closes
	owed    bool               // db-a was written while locked
	grown   map[string]int64   // files grown over the size limit -> their size before
}

type fzWorld struct {
	t        *testing.T
	ctx      context.Context
	ms       *memServer
	srv      *httptest.Server
	d        [3]*fzDev
	g        fzGraph
	head     map[string]int // item -> event the server's head holds
	seenN    int            // snapshots already examined
	blobs    map[string]string
	hookMu   sync.Mutex
	before   func(dev string) // once, before a commit is answered
	during   func()           // once, at the duringIn-th request of duringD
	duringIn int
	duringD  string
	cli      bool   // the next sync of an open browser is the command, not the background push
	drop     string // device whose next commit answer is lost
	failIn   int    // device failDev's n-th request from now fails
	failD    string
	bad      []string
	log      func(f string, a ...any)
	now      time.Time
	mode     os.FileMode
	mans     map[string]*snapshot.Manifest
	last     map[string]string         // computer -> what its newest snapshot changed
	evAt     map[string]map[string]int // snapshot -> item -> event it holds
	covered  []fzLink
}

// fzDiff names what differs between two manifests of a layer.
func fzDiff(a, b *snapshot.Manifest) string {
	var out []string
	files := func(pre string, x, y map[string]snapshot.FileEntry) {
		for k, f := range y {
			if g, ok := x[k]; !ok || !jsonSame(f, g) {
				out = append(out, fmt.Sprintf("%s%s (mode %o->%o, content same %v)", pre, k, g.Mode, f.Mode, jsonSame(f.Chunks, g.Chunks)))
			}
		}
		for k := range x {
			if _, ok := y[k]; !ok {
				out = append(out, pre+k+" gone")
			}
		}
	}
	files("", a.Files, b.Files)
	for id, x := range b.Extensions {
		if y := a.Extensions[id]; y != nil {
			files("add-on ", y.Storage, x.Storage)
			if !jsonSame(x.Entry, y.Entry) {
				out = append(out, fmt.Sprintf("add-on entry %s -> %s", rawJSON(y.Entry), rawJSON(x.Entry)))
			}
		}
	}
	for k, v := range map[string][2]any{"prefs": {a.Prefs, b.Prefs}, "bookmarks": {a.Bookmarks, b.Bookmarks}, "look": {a.Look, b.Look}, "conflicts": {a.Conflicts, b.Conflicts}, "decided": {a.Decided, b.Decided}} {
		if !jsonSame(v[0], v[1]) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return b.Layer + ": " + strings.Join(out, ", ")
}

func (w *fzWorld) flag(cat, f string, a ...any) {
	if b := cat + ": " + fmt.Sprintf(f, a...); !fzIgnored(b) {
		w.bad = append(w.bad, b)
	}
}

func fzDev2Name(i int) string { return string(rune('A' + i)) }

func newFzWorld(t *testing.T) *fzWorld { return newFzWorldMode(t, fzMode) }

// newFzWorldMode: a world whose browsers write files with these permissions.
func newFzWorldMode(t *testing.T, mode os.FileMode) *fzWorld {
	mk, _ := crypt.NewMasterKey()
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		t.Fatal(err)
	}
	// every other history meets a server that knows bundles (DESIGN section 79)
	seed, _ := strconv.Atoi(filepath.Base(strings.TrimSuffix(t.Name(), "/run")))
	w := &fzWorld{mode: mode, t: t, ctx: context.Background(), ms: &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}, bundles: seed%2 == 0},
		g: fzGraph{map[string][]fzEvent{}}, head: map[string]int{}, blobs: map[string]string{}, log: func(string, ...any) {}, now: time.Now().Add(-10 * time.Hour), mans: map[string]*snapshot.Manifest{}, last: map[string]string{}, evAt: map[string]map[string]int{}}
	inner := w.ms.handler(t)
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		dev := deviceOfBearer(r.Header.Get("authorization"))
		commit := strings.HasSuffix(r.URL.Path, "/commits")
		w.hookMu.Lock()
		fail := false
		if w.failIn > 0 && dev == w.failD {
			w.failIn--
			fail = w.failIn == 0
		}
		var h func(string)
		if commit && w.before != nil {
			h, w.before = w.before, nil
		}
		if w.during != nil && dev == w.duringD {
			if w.duringIn--; w.duringIn <= 0 {
				f := w.during
				w.during, h = nil, func(string) { f() }
			}
		}
		drop := commit && w.drop == dev
		w.hookMu.Unlock()
		if fail {
			rw.WriteHeader(400)
			_, _ = rw.Write([]byte(`{"error":"injected"}`))
			return
		}
		if h != nil {
			h(dev)
		}
		if drop {
			rec := httptest.NewRecorder()
			inner.ServeHTTP(rec, r)
			if rec.Code == 201 { // stored: this is the answer that gets lost (a 409 before it arrives)
				w.hookMu.Lock()
				w.drop = ""
				w.hookMu.Unlock()
				rw.WriteHeader(400)
				_, _ = rw.Write([]byte(`{"error":"injected"}`))
				return
			}
			rw.WriteHeader(rec.Code)
			_, _ = rw.Write(rec.Body.Bytes())
			return
		}
		inner.ServeHTTP(rw, r)
	}))
	t.Cleanup(w.srv.Close)
	for _, it := range fzItems {
		w.head[it.name] = w.g.add(it.name, "w0", "start")
	}
	for i := range w.d {
		e, m := newDevice(t, w.srv, keys, fzDev2Name(i))
		root := filepath.Join(e.St.Env.Home, ".mozilla", "firefox") // "use this computer's copy" looks the profile up
		_ = os.MkdirAll(root, 0o700)
		_ = os.WriteFile(filepath.Join(root, "profiles.ini"), []byte("[Profile0]\nName=Work\nIsRelative=0\nPath="+m.Path+"\n"), 0o600)
		// named as an extra root too: on Windows the browser's own folder is elsewhere
		e.Cfg.ExtraRoots = append(e.Cfg.ExtraRoots, discover.Root{Path: root, Family: "firefox"})
		w.d[i] = &fzDev{e: e, m: m, dbs: map[string]*sql.DB{}, at: map[string]int{}}
		for _, it := range fzItems {
			w.d[i].at[it.name] = 0
		}
	}
	w.seed(w.d[0])
	if o := w.d[0].e.SyncProfile(w.ctx, w.d[0].m); o.Err != nil {
		t.Fatal(o.Err)
	}
	for _, d := range w.d[1:] { // the other computers start as copies of the synced profile
		w.put(d, "prefs.js", []byte(`user_pref("extensions.webextensions.uuids", "{\"`+fzExt+`\":\"`+fzUUID+`\"}");`+"\n"))
		if _, err := d.e.RestoreProfile(w.ctx, d.m, RestoreOpts{}); err != nil {
			t.Fatal(err)
		}
		for _, it := range fzItems { // files are found by a fixed add-on uuid
			if got := w.read(d)[it.name]; got != "w0" {
				t.Fatalf("setup: %s is %q after the first restore", it.name, got)
			}
		}
		if o := d.e.SyncProfile(w.ctx, d.m); o.Err != nil {
			t.Fatal(o.Err)
		}
	}
	w.examine(fzOp{}, false)
	return w
}

func (w *fzWorld) seed(d *fzDev) {
	writePlaces(w.t, d.m, false)
	w.sqlExec(d, "places.sqlite", `CREATE TABLE moz_origins (id INTEGER PRIMARY KEY, prefix TEXT NOT NULL, host TEXT NOT NULL, frecency INTEGER NOT NULL, UNIQUE (prefix, host));
CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, from_visit INTEGER, place_id INTEGER, visit_date INTEGER, visit_type INTEGER, session INTEGER, source INTEGER DEFAULT 0 NOT NULL, triggeringPlaceId INTEGER);`)
	writeAddon(w.t, d.m, true)
	pb := prefsText(w.t, d.m)
	con := []string{}
	for i, it := range fzItems {
		switch it.kind {
		case "pref":
			pb += fmt.Sprintf("user_pref(%q, \"w0\");\n", it.path)
		case "container":
			con = append(con, fmt.Sprintf(`{"userContextId":%s,"public":true,"icon":"cart","color":"blue","name":"w0"}`, it.path))
		case "bookmark":
			w.sqlExec(d, "places.sqlite", fmt.Sprintf(`INSERT INTO moz_bookmarks (type,fk,parent,position,title,dateAdded,lastModified,guid) VALUES (1,1,3,%d,'w0',11,21,'%s')`, i, it.path))
		case "db", "addon-db":
			_ = os.MkdirAll(filepath.Dir(filepath.Join(d.m.Path, it.disk())), 0o755)
			w.sqlExec(d, it.disk(), `PRAGMA journal_mode=WAL; CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t VALUES (1,'w0'),(2,'fixed');`)
		case "file", "addon-file":
			w.put(d, it.disk(), []byte("content w0\n"))
		}
	}
	w.put(d, "prefs.js", []byte(pb))
	w.put(d, "containers.json", []byte(`{"version":5,"lastUserContextId":20,"identities":[`+strings.Join(con, ",")+`]}`))
	b, _ := os.ReadFile(filepath.Join(d.m.Path, "extensions.json"))
	s := string(b)
	for _, it := range fzItems {
		if it.kind == "addon" {
			s = strings.Replace(s, `"active":true`, `"active":true,"`+it.path+`":"w0"`, 1)
		}
	}
	w.put(d, "extensions.json", []byte(s))
}

// put writes a file the way a browser does (new file, 0644 less the umask is not relied on) and dates it with the test clock.
func (w *fzWorld) put(d *fzDev, rel string, b []byte) {
	p := filepath.Join(d.m.Path, rel)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	mode := os.FileMode(0o644)
	if w.mode != 0 {
		mode = w.mode
	}
	if err := os.WriteFile(p, b, mode); err != nil {
		w.t.Fatal(err)
	}
	_ = os.Chmod(p, mode)
	_ = os.Chtimes(p, w.now, w.now)
}

// fzBookmarkDate: the date a bookmark edit gets. FOXSYNC_FUZZ_DATES=real takes the wall clock, old a date years before
// every deletion's tombstone (still increasing); the default is the test clock.
func fzBookmarkDate(now time.Time) int64 {
	switch os.Getenv("FOXSYNC_FUZZ_DATES") {
	case "real":
		return time.Now().UnixMicro()
	case "old":
		return now.UnixMicro() - 1_700_000_000_000_000
	}
	return now.UnixMicro()
}

func fzPerm(m uint32) os.FileMode { return os.FileMode(m) }

// fzMode: the permissions a browser gives the files it writes. 0664 is what a login with umask 002 gives.
var fzMode = func() os.FileMode {
	n, _ := strconv.ParseUint(os.Getenv("FOXSYNC_FUZZ_MODE"), 8, 32)
	return os.FileMode(n)
}()

func (w *fzWorld) db(d *fzDev, rel string) (*sql.DB, func()) {
	if db := d.dbs[rel]; db != nil {
		return db, func() {}
	}
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(d.m.Path, rel), nil))
	if err != nil {
		w.t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	return db, func() { _ = db.Close() }
}

func (w *fzWorld) sqlExec(d *fzDev, rel, q string) {
	db, done := w.db(d, rel)
	_, err := db.Exec(q)
	done()
	if err != nil {
		w.t.Fatalf("%s: %s: %v", rel, q, err)
	}
	if !d.open {
		_ = os.Chtimes(filepath.Join(d.m.Path, rel), w.now, w.now)
	}
}

func (w *fzWorld) write(d *fzDev, it fzItem, val string) {
	switch it.kind {
	case "pref":
		m, _, _ := prefs.Parse([]byte(prefsText(w.t, d.m)))
		delete(m, it.path)
		if val != fzGone {
			m[it.path] = val
		}
		w.put(d, "prefs.js", prefs.Serialise(m))
	case "file", "addon-file":
		if val == fzGone {
			_ = os.Remove(filepath.Join(d.m.Path, it.disk()))
			return
		}
		w.put(d, it.disk(), []byte("content "+val+"\n"))
	case "container":
		b, _ := os.ReadFile(filepath.Join(d.m.Path, "containers.json"))
		var doc map[string]any
		_ = json.Unmarshal(b, &doc)
		ids, _ := doc["identities"].([]any)
		for _, x := range ids {
			if o := x.(map[string]any); fmt.Sprint(o["userContextId"]) == it.path {
				o["name"] = val
			}
		}
		b, _ = json.Marshal(doc)
		w.put(d, "containers.json", b)
	case "addon":
		b, _ := os.ReadFile(filepath.Join(d.m.Path, "extensions.json"))
		re := regexp.MustCompile(`"` + it.path + `":"[^"]*"`)
		w.put(d, "extensions.json", re.ReplaceAll(b, []byte(`"`+it.path+`":"`+val+`"`)))
	case "bookmark":
		if val == fzGone {
			w.sqlExec(d, "places.sqlite", fmt.Sprintf(`DELETE FROM moz_bookmarks WHERE guid='%s'`, it.path))
			return
		}
		w.sqlExec(d, "places.sqlite", fmt.Sprintf(`UPDATE moz_bookmarks SET title='%s', lastModified=%d WHERE guid='%s'`, val, fzBookmarkDate(w.now), it.path))
	case "db", "addon-db":
		w.sqlExec(d, it.disk(), `UPDATE t SET v='`+val+`' WHERE id=1`)
	}
}

func (w *fzWorld) edit(i int, it fzItem, val string) {
	d := w.d[i]
	// a deleted bookmark cannot be edited: there is nothing left to click on
	if w.g.ev[it.name][d.at[it.name]].val == fzGone && (val == fzGone || it.kind == "bookmark") {
		return
	}
	w.write(d, it, val)
	delete(d.grown, it.disk()) // the browser wrote or removed it itself
	d.at[it.name] = w.g.add(it.name, val, fzDev2Name(i), d.at[it.name])
	d.dirty = true
	d.owed = d.owed || (d.locked && it.name == "db-a")
}

var fzTok = regexp.MustCompile(`\bw\d+\b`)

func tok(b []byte) string {
	if m := fzTok.Find(b); m != nil {
		return string(m)
	}
	return fzGone
}

// read returns the value of every item on a disk.
func (w *fzWorld) read(d *fzDev) map[string]string {
	out := map[string]string{}
	pm, _, _ := prefs.Parse([]byte(prefsText(w.t, d.m)))
	cb, _ := os.ReadFile(filepath.Join(d.m.Path, "containers.json"))
	xb, _ := os.ReadFile(filepath.Join(d.m.Path, "extensions.json"))
	pl, plDone := w.db(d, "places.sqlite")
	defer plDone()
	for _, it := range fzItems {
		v := fzGone
		switch it.kind {
		case "pref":
			if s, ok := pm[it.path].(string); ok {
				v = s
			}
		case "file", "addon-file":
			b, _ := os.ReadFile(filepath.Join(d.m.Path, it.disk()))
			v = tok(b)
		case "container":
			v = containerVal(cb, it.path)
		case "addon":
			v = tok(regexp.MustCompile(`"` + it.path + `":"[^"]*"`).Find(xb))
		case "bookmark":
			_ = pl.QueryRow(`SELECT title FROM moz_bookmarks WHERE guid=?`, it.path).Scan(&v)
		case "db", "addon-db":
			db, done := w.db(d, it.disk())
			if err := db.QueryRow(`SELECT v FROM t WHERE id=1`).Scan(&v); err != nil {
				v = "?" + err.Error()
			}
			done()
		}
		out[it.name] = v
	}
	return out
}

func containerVal(b []byte, id string) string {
	var doc struct {
		Identities []struct {
			ID   int    `json:"userContextId"`
			Name string `json:"name"`
		} `json:"identities"`
	}
	_ = json.Unmarshal(b, &doc)
	for _, x := range doc.Identities {
		if strconv.Itoa(x.ID) == id {
			return x.Name
		}
	}
	return fzGone
}

func (w *fzWorld) content(f snapshot.FileEntry, isDB bool) []byte {
	key := strings.Join(f.Chunks, ",")
	if v, ok := w.blobs[key]; ok {
		return []byte(v)
	}
	var buf []byte
	for _, c := range f.Chunks {
		b, err := w.d[0].e.Keys.OpenBlob(c, w.ms.blobs[c])
		if err != nil {
			w.flag("refused", "blob of a committed file cannot be read: %v", err)
			return nil
		}
		buf = append(buf, b...)
	}
	if isDB {
		p := filepath.Join(w.t.TempDir(), "x.sqlite")
		_ = os.WriteFile(p, buf, 0o600)
		db, _ := sql.Open("sqlite", fsutil.SQLiteURI(p, nil))
		var v string
		_ = db.QueryRow(`SELECT v FROM t WHERE id=1`).Scan(&v)
		_ = db.Close()
		buf = []byte(v)
	}
	w.blobs[key] = string(buf)
	return buf
}

// manVals returns the value of every item a manifest holds.
func (w *fzWorld) manVals(man *snapshot.Manifest) map[string]string {
	out := map[string]string{}
	for _, it := range fzItems {
		if it.layer != man.Layer {
			continue
		}
		v := fzGone
		switch it.kind {
		case "pref":
			if s, ok := man.Prefs[it.path].(string); ok {
				v = s
			}
		case "file", "db":
			if f, ok := man.Files[it.path]; ok {
				v = tok(w.content(f, it.kind == "db"))
			}
		case "container":
			if f, ok := man.Files["containers.json"]; ok {
				v = containerVal(w.content(f, false), it.path)
			}
		case "bookmark":
			if man.Bookmarks != nil {
				if n, ok := man.Bookmarks.Nodes[it.path]; ok {
					v = n.Title
				}
			}
		case "addon", "addon-file", "addon-db":
			x := man.Extensions[fzExt]
			if x == nil {
				break
			}
			if it.kind == "addon" {
				v = tok(x.Entry[it.path])
			} else if f, ok := x.Storage["|"+it.path]; ok {
				v = tok(w.content(f, it.kind == "addon-db"))
			}
		}
		out[it.name] = v
	}
	return out
}

func fzEntryItem(c snapshot.ConflictEntry) *fzItem {
	for i, it := range fzItems {
		ok := false
		switch it.kind {
		case "pref", "bookmark":
			ok = c.Kind == it.kind && c.Key == it.path
		case "file", "db":
			ok = c.Kind == "file" && c.Key == it.path
		case "container":
			k := "containers.json#" + it.path
			ok = c.Kind == "keyed-json" && (c.Key == k || c.Key == k+"#name")
		case "addon":
			ok = c.Kind == "extension" && c.Key == "extension:"+fzExt+"#"+it.path
		case "addon-file", "addon-db":
			ok = c.Kind == "extension-file" && c.Key == fzExt+"/|"+it.path
		}
		if ok {
			return &fzItems[i]
		}
	}
	return nil
}

func (w *fzWorld) other(it *fzItem, c snapshot.ConflictEntry) string {
	if f, ok := c.OtherFile(); ok {
		return tok(w.content(f, strings.HasSuffix(it.kind, "db")))
	}
	return tok(c.Other)
}

func fzEntryKey(c snapshot.ConflictEntry) string { return merge.EntryKey(c) }

// examine walks the snapshots committed since the last call and judges the conflicts they add. owner says the values
// were put there on purpose by an owner action of that computer (make current, use local, resolve).
func (w *fzWorld) examine(op fzOp, owner bool, src ...string) (commits map[string]int) {
	commits = map[string]int{}
	w.ms.mu.Lock()
	n := w.ms.n
	w.ms.mu.Unlock()
	probe := &memServer{}
	for i := w.seenN + 1; i <= n; i++ {
		probe.n = i - 1
		id := probe.newID()
		sn := w.ms.snaps[id]
		blob := sn["manifest_blob"].(string)
		raw, err := w.d[0].e.Keys.OpenBlob(blob, w.ms.blobs[blob])
		var man *snapshot.Manifest
		if err == nil {
			man, err = snapshot.ParseManifest(raw)
		}
		if err != nil {
			w.t.Fatalf("manifest %s: %v", id, err)
		}
		w.mans[id] = man
		dev := sn["device_id"].(string)
		commits[dev]++
		if p, ok := sn["parent_id"].(string); ok && w.mans[p] != nil {
			w.last[dev] = fzDiff(w.mans[p], man)
		}
		had := map[string]bool{}
		if p, ok := sn["parent_id"].(string); ok && w.mans[p] != nil {
			for _, c := range append(append([]snapshot.ConflictEntry(nil), w.mans[p].Conflicts...), w.mans[p].Decided...) {
				had[fzEntryKey(c)] = true
			}
		}
		vals := w.manVals(man)
		di := int(dev[0] - 'A')
		ownerCommit := owner && di == op.Dev
		for name, v := range vals {
			cur := w.g.ev[name][w.head[name]].val
			if v == cur {
				continue
			}
			evs := w.g.withVal(name, v)
			if len(evs) == 0 {
				w.flag("refused", "%s holds %s, which nobody wrote", name, v)
				w.log("snapshot %s of %s changed %s", id, dev, w.last[dev])
				continue
			}
			if ownerCommit {
				// the newest write of this value that the owner's computer can know of: in the head's history or
				// on its own disk. Another computer's write that was never synced may hold the same value.
				from, at := evs[0], w.d[di].at[name]
				canKnow := w.g.ancestors(name, w.head[name], at)
				for _, x := range evs {
					if canKnow[x] {
						from = x
						break
					}
				}
				if len(src) > 0 {
					from = w.evAt[src[0]][name] // the version that was made current
				}
				if op.Kind == "uselocal" && w.g.ev[name][at].val == v {
					from = at
				}
				w.head[name] = w.g.add(name, v, dev+" owner", from, w.head[name])
				continue
			}
			w.head[name] = evs[0]
			for _, x := range evs { // the committing computer's own write, when it is one of them
				if x == w.d[di].at[name] {
					w.head[name] = x
				}
			}
		}
		w.evAt[id] = map[string]int{}
		for name := range vals {
			w.evAt[id][name] = w.head[name]
		}
		if owner && op.Kind == "resolve" {
			continue // a resolve only moves entries
		}
		for _, c := range man.Conflicts {
			if had[fzEntryKey(c)] {
				continue
			}
			had[fzEntryKey(c)] = true
			it := fzEntryItem(c)
			if it == nil {
				w.flag("false-conflict other", "%s %s (kept %s, other %.80s) in step %s", c.Kind, c.Key, c.Kept, c.Other, op)
				continue
			}
			k, o := vals[it.name], w.other(it, c)
			x, y, ok := w.g.concurrent(it.name, k, o)
			if !ok {
				w.flag("false-conflict "+it.kind, "%s: %s kept over %s in step %s (snapshot by %s); history %s", it.name, k, o, op, dev, w.history(it.name))
				continue
			}
			w.g.ev[it.name][x].parents = append(w.g.ev[it.name][x].parents, y) // decided: whoever has x knows y
		}
	}
	w.seenN = n
	return commits
}

func (w *fzWorld) history(item string) string {
	var s []string
	for i, e := range w.g.ev[item] {
		s = append(s, fmt.Sprintf("%d=%s by %s after %v", i, e.val, e.by, e.parents))
	}
	return strings.Join(s, "; ")
}

// refresh notes what a sync put on the disk.
func (w *fzWorld) refresh(i int, good bool) {
	d := w.d[i]
	for name, v := range w.read(d) {
		cur := d.at[name]
		if h := w.head[name]; w.g.ev[name][h].val == v && (w.g.ev[name][cur].val != v || (good && !d.open)) {
			d.at[name] = h
			continue
		}
		if w.g.ev[name][cur].val == v {
			continue
		}
		evs := w.g.withVal(name, v)
		if len(evs) == 0 {
			w.flag("lost", "%s: disk of %s holds %q, which nobody wrote", name, fzDev2Name(i), v)
			continue
		}
		d.at[name] = evs[0]
	}
}

// noChange finds the writes on a computer that the coming sync cannot see as a change, and returns what to add to the
// graph when it succeeds. A three-way merge compares values, not the steps that led to them (DESIGN section 50: "a value
// back at the base is forgotten"). Without this an owner going back to an earlier version looked like a lost write.
func (w *fzWorld) noChange(i int) func() {
	d := w.d[i]
	var links []fzLink
	disk := w.read(d)
	for _, it := range fzItems {
		base, err := d.e.St.Base(d.m.Key(), it.layer)
		if _, grown := d.grown[it.disk()]; grown || err != nil || w.evAt[base] == nil {
			continue
		}
		n, x, h, b := it.name, d.at[it.name], w.head[it.name], w.evAt[base][it.name]
		v, hv, bv := disk[n], w.g.ev[n][h].val, w.g.ev[n][b].val
		if w.g.ev[n][x].val != v || !w.g.ancestors(n, x)[b] { // only writes made on top of what was synced
			continue
		}
		var from, to int
		switch {
		case v == hv: // the head already holds the same: the two are one change
			from, to = x, h
		case v == bv: // changed and changed back since the last sync
			from, to = x, b
		case hv == bv: // the head went away and came back: this computer's change goes on top of it
			from, to = h, x
		default:
			continue
		}
		if from != to {
			links = append(links, fzLink{n, from, to})
		}
	}
	return func() {
		w.covered = append(w.covered, links...)
	}
}

func (w *fzWorld) daemon(i int) (bool, error) {
	d := w.d[i]
	var err error
	seen := w.noChange(i)
	if d.open && !w.cli {
		_, err = d.e.PushProfile(w.ctx, d.m)
	} else {
		o := d.e.SyncProfile(w.ctx, d.m)
		err = o.Err
		if err == nil && o.Conflict != nil {
			err = o.Conflict
		}
	}
	if err == nil {
		seen()
	}
	return err == nil, err
}

func (w *fzWorld) step(op fzOp) {
	d := w.d[op.Dev]
	w.now = w.now.Add(5 * time.Second)
	before := [3]struct{ dirty, noise bool }{}
	for i, x := range w.d {
		before[i].dirty, before[i].noise = x.dirty, x.noise
	}
	injected := false
	sync := func(i int) {
		x := w.d[i]
		x.dirty, x.noise = x.owed, false
		ok, err := w.daemon(i)
		if !ok {
			x.dirty, x.noise = before[i].dirty || x.dirty, before[i].noise || x.noise
			if !strings.Contains(err.Error(), "injected") {
				w.flag("refused", "step %s: %v", op, err)
			} else {
				x.dirty = true
			}
		}
	}
	judge := func(devs ...int) {
		c := w.examine(op, false)
		for _, i := range devs {
			if c[fzDev2Name(i)] > 0 && !before[i].dirty && !injected {
				if before[i].noise {
					w.flag("noise-commit", "%s committed %d in step %s after rewrites of unchanged content only: %s", fzDev2Name(i), c[fzDev2Name(i)], op, w.last[fzDev2Name(i)])
				} else {
					w.flag("idle-commit", "%s committed %d in step %s although nothing was written: %s", fzDev2Name(i), c[fzDev2Name(i)], op, w.last[fzDev2Name(i)])
				}
			}
			w.refresh(i, op.Kind != "midclose")
		}
	}
	closeIt := func() {
		for _, db := range d.dbs {
			_ = db.Close()
		}
		for rel := range d.dbs {
			_ = os.Chtimes(filepath.Join(d.m.Path, rel), w.now, w.now)
		}
		d.dbs = map[string]*sql.DB{}
		w.put(d, "prefs.js", []byte(prefsText(w.t, d.m))) // written again on every exit
		d.release()
		d.open, d.noise = false, true
		d.dirty = d.dirty || d.owed
		d.locked, d.owed = false, false
	}
	switch op.Kind {
	case "grow": // the file outgrows the size limit: it is not synced, and nothing may overwrite or remove it
		rel := fzItems[op.Arg].disk()
		p := filepath.Join(d.m.Path, rel)
		if fi, err := os.Stat(p); err == nil && fi.Size() <= keptLimit {
			if d.grown == nil {
				d.grown = map[string]int64{}
			}
			d.grown[rel] = fi.Size()
			if err := os.Truncate(p, keptLimit+4096); err != nil {
				w.t.Fatal(err)
			}
			_ = os.Chtimes(p, fi.ModTime(), fi.ModTime())
		}
	case "shrink":
		for rel, size := range d.grown {
			p := filepath.Join(d.m.Path, rel)
			fi, err := os.Stat(p)
			if err == nil && fi.Size() > keptLimit {
				if err := os.Truncate(p, size); err != nil {
					w.t.Fatal(err)
				}
				_ = os.Chtimes(p, fi.ModTime(), fi.ModTime())
				d.dirty = true // what it holds may not have gone up yet
			} else if err != nil {
				w.flag("lost", "%s: the file that was too large on %s is gone", rel, fzDev2Name(op.Dev))
			}
			delete(d.grown, rel)
		}
	case "edit":
		w.edit(op.Dev, fzItems[op.Arg], fmt.Sprintf("w%d", op.ID))
	case "delete":
		w.edit(op.Dev, fzItems[op.Arg], fzGone)
	case "open":
		if d.open {
			return
		}
		d.open, d.noise, d.release = true, true, holdProfileOpen(w.t, d.m.Path)
		for _, it := range append([]fzItem{{kind: "db", path: "places.sqlite"}}, fzItems...) {
			if it.kind != "db" && it.kind != "addon-db" {
				continue
			}
			db, _ := w.db(d, it.disk())
			q := `PRAGMA journal_mode=WAL; `
			if op.Arg == 0 && it.name == "db-a" {
				q = `PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE; COMMIT;`
				d.locked, d.owed = true, d.dirty
			}
			if _, err := db.Exec(q); err != nil {
				w.t.Fatal(err)
			}
			d.dbs[it.disk()] = db
		}
	case "close":
		if !d.open {
			return
		}
		closeIt()
	case "touch": // the browser writes to its databases without changing what they hold
		d.noise = true
		for _, it := range fzItems {
			if it.kind == "db" || it.kind == "addon-db" {
				w.sqlExec(d, it.disk(), `UPDATE t SET v='tmp' WHERE id=2; UPDATE t SET v='fixed' WHERE id=2`)
			}
		}
	case "sync":
		sync(op.Dev)
		judge(op.Dev)
	case "race":
		w.before = func(string) { sync(op.Arg) }
		sync(op.Dev)
		w.before = nil
		judge(op.Dev, op.Arg)
	case "midedit":
		it, val := fzItems[op.Arg], fmt.Sprintf("w%d", op.ID)
		if d.open {
			w.before = func(string) { w.edit(op.Dev, it, val) }
		}
		sync(op.Dev)
		w.before = nil
		judge(op.Dev)
	case "midclose": // the owner saves something and closes the browser while a sync is running
		if d.open {
			w.hookMu.Lock()
			w.duringD, w.duringIn, w.cli = fzDev2Name(op.Dev), 1+op.Arg2%12, op.Arg2&(1<<12) != 0
			w.during = func() {
				w.edit(op.Dev, fzItems[op.Arg], fmt.Sprintf("w%d", op.ID))
				closeIt()
			}
			w.hookMu.Unlock()
			injected = true
		}
		sync(op.Dev)
		w.hookMu.Lock()
		w.during, w.cli = nil, false
		w.hookMu.Unlock()
		judge(op.Dev)
	case "lostanswer":
		w.drop, injected = fzDev2Name(op.Dev), true
		sync(op.Dev)
		w.drop = ""
		judge(op.Dev)
	case "fail":
		w.failIn, w.failD, injected = op.Arg, fzDev2Name(op.Dev), true
		sync(op.Dev)
		w.failIn = 0
		judge(op.Dev)
	case "restart":
		old := d.e
		e := *old
		e.ks = newKeyState()
		for k, v := range old.ks.held {
			e.ks.held[k] = v
		}
		d.e = &e
	case "restore": // the owner goes back to an old version of one layer
		layer := []string{"common", "firefox"}[op.Arg%2]
		id := w.pick(layer, op.Arg2)
		if d.open || id == "" || id == w.ms.heads[d.m.LogicalID+"/"+layer] {
			return
		}
		sync(op.Dev) // the GUI restores a synced profile; unsynced edits would be dropped on purpose
		judge(op.Dev)
		if id == w.ms.heads[d.m.LogicalID+"/"+layer] {
			return
		}
		if _, err := d.e.RestoreProfile(w.ctx, d.m, RestoreOpts{Snapshot: id}); err != nil {
			w.flag("refused", "step %s: %v", op, err)
			return
		}
		d.dirty = true
		vals := w.read(d)
		for _, it := range fzItems {
			if fi, err := os.Stat(filepath.Join(d.m.Path, it.disk())); it.layer != layer || (err == nil && fi.Size() > keptLimit) {
				continue
			}
			evs := w.g.withVal(it.name, vals[it.name])
			if len(evs) == 0 {
				w.flag("lost", "%s: restore wrote %q", it.name, vals[it.name])
				continue
			}
			if w.g.ev[it.name][w.head[it.name]].val != vals[it.name] {
				d.at[it.name] = w.g.add(it.name, vals[it.name], fzDev2Name(op.Dev)+" restore", w.evAt[id][it.name], w.head[it.name], d.at[it.name])
			} else {
				d.at[it.name] = w.head[it.name]
			}
		}
	case "makecurrent":
		layer := []string{"common", "firefox"}[op.Arg%2]
		id := w.pick(layer, op.Arg2)
		if id == "" || id == w.ms.heads[d.m.LogicalID+"/"+layer] {
			return
		}
		if _, err := d.e.MakeCurrent(w.ctx, d.m.LogicalID, layer, id); err != nil {
			w.flag("refused", "step %s: %v", op, err)
		}
		w.examine(op, true, id)
	case "uselocal":
		if _, err := d.e.UseLocal(w.ctx, d.m.Path); err != nil {
			w.flag("refused", "step %s: %v", op, err)
			return
		}
		w.examine(op, true)
		for n, v := range w.read(d) { // this computer's copy is what the head holds now, on purpose
			if h := w.head[n]; w.g.ev[n][h].val == v {
				w.g.ev[n][h].parents = append(w.g.ev[n][h].parents, fzNot(d.at[n], h)...)
				d.at[n] = h
			}
		}
	case "resolve":
		cv, err := d.e.Conflicts(w.ctx, d.m.LogicalID)
		if err != nil || len(cv) == 0 {
			return
		}
		sort.Slice(cv, func(i, j int) bool { return cv[i].Kind+cv[i].Key < cv[j].Kind+cv[j].Key })
		c := cv[op.Arg%len(cv)]
		act := []string{"keep_current", "keep_other"}[op.Arg2%2]
		sync(op.Dev)
		judge(op.Dev)
		if _, err := d.e.ResolveConflicts(w.ctx, d.m.LogicalID, c.Layer, w.ms.heads[d.m.LogicalID+"/"+c.Layer], map[string]string{c.ID: act}); err != nil {
			if !strings.Contains(err.Error(), "swap") && !strings.Contains(err.Error(), "no longer") {
				w.log("   resolve: %v", err)
			}
		}
		w.examine(op, true)
		w.refresh(op.Dev, true)
	}
}

func fzNot(x, not int) []int {
	if x == not {
		return nil
	}
	return []int{x}
}

// pick returns a snapshot of the layer, back steps before the head.
func (w *fzWorld) pick(layer string, back int) string {
	var ids []string
	for id := w.ms.heads[w.d[0].m.LogicalID+"/"+layer]; id != ""; {
		ids = append(ids, id)
		p, _ := w.ms.snaps[id]["parent_id"].(string)
		id = p
	}
	if len(ids) < 2 {
		return ""
	}
	return ids[1+back%(len(ids)-1)]
}

// finish closes every browser, syncs until quiet and checks that everybody holds the newest value of every item.
func (w *fzWorld) finish() {
	id := 1 << 20
	do := func(kind string, dev int) {
		if len(w.bad) == 0 {
			id++
			w.step(fzOp{ID: id, Kind: kind, Dev: dev})
		}
	}
	for i := range w.d {
		do("close", i)
		do("shrink", i)
	}
	for r := 0; r < 3; r++ {
		for i := range w.d {
			do("sync", i)
		}
	}
	if len(w.bad) > 0 {
		return
	}
	n := w.ms.n
	for i := range w.d {
		do("sync", i)
	}
	if w.ms.n != n {
		w.flag("unquiet", "%d commits after three rounds without a change", w.ms.n-n)
	}
	v0 := w.read(w.d[0])
	for i, d := range w.d {
		for name, v := range w.read(d) {
			if v != v0[name] {
				w.flag("unquiet", "%s: A has %s, %s has %s; history %s", name, v0[name], fzDev2Name(i), v, w.history(name))
			}
		}
	}
	for _, it := range fzItems {
		know := w.g.ancestors(it.name, w.g.withVal(it.name, v0[it.name])...)
		listed := map[string]bool{} // the head lists the value as a loser (a second loss of the same value is not listed twice)
		if man := w.mans[w.ms.heads[w.d[0].m.LogicalID+"/"+it.layer]]; man != nil {
			for _, c := range append(append([]snapshot.ConflictEntry(nil), man.Conflicts...), man.Decided...) {
				if x := fzEntryItem(c); x != nil && x.name == it.name {
					listed[w.other(x, c)] = true
				}
			}
		}
		// going back to a value the final writer had seen leaves nothing to decide (a three-way merge sees no change),
		// and whatever that step replaced is replaced knowingly
		seen := map[string]bool{}
		for x := range know {
			seen[w.g.ev[it.name][x].val] = true
		}
		for x, e := range w.g.ev[it.name] {
			if seen[e.val] || listed[e.val] {
				for y := range w.g.ancestors(it.name, x) {
					know[y] = true
				}
			}
		}
		for more := true; more; {
			more = false
			for _, l := range w.covered {
				if l.item == it.name && know[l.to] && !know[l.from] {
					for y := range w.g.ancestors(it.name, l.from) {
						know[y] = true
					}
					more = true
				}
			}
		}
		for x, e := range w.g.ev[it.name] {
			if !know[x] {
				w.flag("lost "+it.kind, "%s: final value %s, but write %d (%s by %s) was made without it being known or recorded; history %s", it.name, v0[it.name], x, e.val, e.by, w.history(it.name))
				break
			}
		}
	}
}

// fzRun plays the steps and returns the first problem ("" = none).
func fzRun(t *testing.T, ops []fzOp, verbose bool) string {
	res := ""
	t.Run("run", func(t *testing.T) {
		w := newFzWorld(t)
		if verbose {
			w.log = t.Logf
		}
		for _, op := range ops {
			w.log("%s", op)
			w.step(op)
			if len(w.bad) > 0 {
				break
			}
		}
		if len(w.bad) == 0 {
			w.finish()
		}
		for _, d := range w.d {
			for _, db := range d.dbs {
				_ = db.Close()
			}
			if d.open {
				d.release()
			}
		}
		if len(w.bad) > 0 {
			res = w.bad[0]
		}
	})
	return res
}

// fzIgnored: categories left out by FOXSYNC_FUZZ_IGNORE (comma separated prefixes).
func fzIgnored(b string) bool {
	for _, p := range strings.Split(os.Getenv("FOXSYNC_FUZZ_IGNORE"), ",") {
		if p != "" && strings.HasPrefix(b, p) {
			return true
		}
	}
	return false
}

func fzSig(s string) string { c, _, _ := strings.Cut(s, ":"); return c }

// fzShrink removes steps while the same kind of problem remains.
func fzShrink(t *testing.T, ops []fzOp, sig string) []fzOp {
	for size := len(ops) / 2; size >= 1; {
		cut := false
		for i := 0; i+size <= len(ops); {
			try := append(append([]fzOp(nil), ops[:i]...), ops[i+size:]...)
			if fzSig(fzRun(t, try, false)) == sig {
				ops, cut = try, true
			} else {
				i += size
			}
		}
		if size == 1 && !cut {
			break
		}
		if size > 1 {
			size /= 2
		}
	}
	return ops
}

func fzEnv(name string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return n
	}
	return def
}

func TestFuzzConflicts(t *testing.T) {
	t.Parallel()
	steps := fzEnv("FOXSYNC_FUZZ_STEPS", 60)
	from, n := fzEnv("FOXSYNC_FUZZ_FROM", 1), fzEnv("FOXSYNC_FUZZ_SEEDS", 0)
	if s := fzEnv("FOXSYNC_FUZZ_SEED", 0); s > 0 {
		from, n = s, 1
	}
	if n == 0 {
		t.Skip("set FOXSYNC_FUZZ_SEEDS=<n> or FOXSYNC_FUZZ_SEED=<seed>")
	}
	// files can grow over the size limit, shortened here (t.Setenv does not go with parallel seeds)
	for k, v := range map[string]string{"FOXSYNC_TEST": "1", "FOXSYNC_TEST_MAX_FILE_BYTES": strconv.Itoa(keptLimit)} {
		old, had := os.LookupEnv(k)
		_ = os.Setenv(k, v)
		defer func() {
			if had {
				_ = os.Setenv(k, old)
			} else {
				_ = os.Unsetenv(k)
			}
		}()
	}
	var mu sync.Mutex
	bySig := map[string][]string{}
	t.Run("seeds", func(t *testing.T) {
		sem := make(chan struct{}, fzEnv("FOXSYNC_FUZZ_JOBS", runtime.NumCPU()))
		for seed := from; seed < from+n; seed++ {
			t.Run(strconv.Itoa(seed), func(t *testing.T) {
				t.Parallel()
				sem <- struct{}{}
				defer func() { <-sem }()
				ops := fzOps(int64(seed), steps)
				bad := fzRun(t, ops, os.Getenv("FOXSYNC_FUZZ_VERBOSE") != "")
				if bad == "" {
					return
				}
				line := fmt.Sprintf("seed %d: %s", seed, bad)
				if os.Getenv("FOXSYNC_FUZZ_SHRINK") != "" {
					ops = fzShrink(t, ops, fzSig(bad))
					line = fmt.Sprintf("seed %d: %s", seed, fzRun(t, ops, false))
					for _, o := range ops {
						line += "\n      " + o.String()
					}
				}
				mu.Lock()
				bySig[fzSig(bad)] = append(bySig[fzSig(bad)], line)
				mu.Unlock()
			})
		}
	})
	var sigs []string
	bad := 0
	for s, l := range bySig {
		sigs = append(sigs, s)
		bad += len(l)
	}
	sort.Strings(sigs)
	for _, s := range sigs {
		l := bySig[s]
		sort.Slice(l, func(i, j int) bool { return len(l[i]) < len(l[j]) })
		t.Logf("%-28s %d of %d seeds", s, len(l), n)
		for i := 0; i < len(l) && i < fzEnv("FOXSYNC_FUZZ_SHOW", 2); i++ {
			t.Logf("   %s", l[i])
		}
	}
	if bad > 0 {
		t.Fatalf("%d of %d seeds failed", bad, n)
	}
}

// ---- containers made on several computers (DESIGN section 68) ----

// ctDisk is a container file as the test reads it; tag is a field the merge carries along, so a container stays
// recognisable through renames and renumbering.
type ctDisk struct {
	Last       int64     `json:"lastUserContextId"`
	Version    int       `json:"version"`
	Identities []ctEntry `json:"identities"`
}

type ctEntry struct {
	ID   int64  `json:"userContextId"`
	Name string `json:"name"`
	Tag  string `json:"tag"`
	L10n string `json:"l10nId"`
}

func ctRead(t *testing.T, d *fzDev) (doc ctDisk, raw map[string]any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(d.m.Path, "containers.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(b, &raw)
	return doc, raw
}

func ctWrite(t *testing.T, d *fzDev, raw map[string]any) {
	b, _ := json.Marshal(raw)
	if err := os.WriteFile(filepath.Join(d.m.Path, "containers.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func ctCookies(t *testing.T, d *fzDev, q string, args ...any) (out map[string]string) {
	t.Helper()
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(d.m.Path, "cookies.sqlite"), nil))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if q != "" {
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.Query(`SELECT originAttributes || ' ' || name, value FROM moz_cookies`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out = map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		out[k] = v
	}
	return out
}

// TestFuzzContainers: computers make and rename containers, log in in them, open and close their browsers, sync and
// lose their records in a random order. A cookie is tagged with its container and must always be under its number.
func TestFuzzContainers(t *testing.T) {
	t.Parallel()
	from, n := fzEnv("FOXSYNC_FUZZ_SEED", 1), fzEnv("FOXSYNC_FUZZ_CONTAINER_SEEDS", 12)
	if os.Getenv("FOXSYNC_FUZZ_SEED") != "" {
		n = 1
	}
	from = fzEnv("FOXSYNC_FUZZ_CONTAINER_FROM", from) // a range that does not start at 1
	for seed := from; seed < from+n; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			fzContainers(t, int64(seed))
		})
	}
}

func fzContainers(t *testing.T, seed int64) {
	old := seed%2 == 1 // computer C runs a version without container ids
	b7 := seed%4 >= 2  // everything was linked and synced by such a version, and the computers update one by one
	ctx := context.Background()
	mk, _ := crypt.NewMasterKey()
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		t.Fatal(err)
	}
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	inner := ms.handler(t)
	var startAfter atomic.Int64 // the browser of starting starts at this request of the apply
	var starting func()
	var drop atomic.Bool // the answer to the next commit is lost
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/commits") && drop.Load() {
			rec := httptest.NewRecorder()
			inner.ServeHTTP(rec, req)
			if rec.Code == 201 {
				drop.Store(false)
				rw.WriteHeader(400)
				_, _ = rw.Write([]byte(`{"error":"injected"}`))
				return
			}
			rw.WriteHeader(rec.Code)
			_, _ = rw.Write(rec.Body.Bytes())
			return
		}
		if startAfter.Add(-1) == 0 {
			starting()
		}
		inner.ServeHTTP(rw, req)
	}))
	t.Cleanup(srv.Close)
	var d [4]*fzDev // the last one is a second profile of computer A, bound to the same synced profile
	// some computers run Firefox 162, the others an older one; one of those is upgraded half way
	pick := rand.New(rand.NewSource(seed + 1<<40))
	is162 := [3]bool{pick.Intn(2) == 0, pick.Intn(2) == 0, pick.Intn(2) == 0}
	upgraded := pick.Intn(3)
	firefox := func(i int) bool { return is162[i%3] } // d[3] is computer A's second profile
	made := map[string]bool{"d1": true, "d2": true, "d3": true, "d4": true, "home": true}
	more := []string{`{"userContextId":6,"name":"Home","tag":"home"}`}
	if b7 {
		more = append(more, `{"userContextId":7,"name":"nt-1","tag":"t-1"}`, `{"userContextId":8,"name":"nt-2","tag":"t-2"}`)
		made["t-1"], made["t-2"] = true, true
	}
	list := func(last int, new162 bool, more ...string) string {
		extra := strings.Join(append([]string{""}, more...), ",")
		if new162 {
			return ffList(9, last, `{"userContextId":1},{"userContextId":2},{"userContextId":3},{"userContextId":4}`+extra, "", nil)
		}
		return ffList(5, last, `{"userContextId":1,"l10nId":"user-context-personal"},{"userContextId":2,"l10nId":"user-context-work"},{"userContextId":3,"l10nId":"user-context-banking"},{"userContextId":4,"l10nId":"user-context-shopping"}`+extra, "", nil)
	}
	for i := range d {
		var e *Engine
		var m state.Mapping
		if i < 3 {
			e, m = newDevice(t, srv, keys, fzDev2Name(i))
		} else {
			e, m = d[0].e, d[0].m
			m.Path = t.TempDir()
			e.Cfg.Mappings = append(e.Cfg.Mappings, m)
		}
		d[i] = &fzDev{e: e, m: m}
		e.plainContainers = i == 2 && old || b7
		if err := os.WriteFile(filepath.Join(m.Path, "containers.json"), []byte(list(5+len(more), firefox(i), more...)), 0o600); err != nil {
			t.Fatal(err)
		}
		ctCookies(t, d[i], `CREATE TABLE moz_cookies (id INTEGER PRIMARY KEY, originAttributes TEXT, name TEXT, value TEXT, UNIQUE (originAttributes, name))`)
		writePrefs(t, m, `user_pref("a.b", "c");`)
		if i == 0 {
			if err := os.MkdirAll(filepath.Join(m.Path, "chrome"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(m.Path, "chrome", "userChrome.css"), []byte("x{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			if o := e.SyncProfile(ctx, m); o.Err != nil {
				t.Fatal(o.Err)
			}
		} else if _, err := e.RestoreProfile(ctx, m, RestoreOpts{}); err != nil {
			t.Fatal(err)
		}
		if b7 {
			ctCookies(t, d[i], `INSERT INTO moz_cookies (originAttributes, name, value) VALUES ('^userContextId=7','a','t-1'), ('^userContextId=8','b','t-2')`)
		}
	}
	r := rand.New(rand.NewSource(seed))
	var history []string
	serial := 0
	// what every name ever given stands for: names are unique, so they say which data belongs under them
	of := map[string]string{"Home": "home", "nt-1": "t-1", "nt-2": "t-2", "d1": "d1", "d2": "d2", "d3": "d3", "d4": "d4", "Personal": "d1", "Work": "d2", "Banking": "d3", "Shopping": "d4"}
	// called is what a container is known by here: Firefox's own unedited ones have no name
	called := func(id int64, name, l10n string) string {
		if name != "" {
			return name
		}
		for n, x := range []string{"personal", "work", "banking", "shopping"} {
			if l10n == "user-context-"+x { // one that moved to another number
				return fmt.Sprint("d", n+1)
			}
		}
		if id <= 4 {
			return fmt.Sprint("d", id)
		}
		return ""
	}
	entryName := func(c map[string]any) string {
		n, _ := c["name"].(string)
		l, _ := c["l10nId"].(string)
		return called(int64(c["userContextId"].(float64)), n, l)
	}
	// asFirefox is how computer i's Firefox writes its list: 162 has no l10nId on its own containers
	asFirefox := func(i int, raw map[string]any) {
		if !firefox(i) {
			return
		}
		raw["version"] = 9
		for _, x := range raw["identities"].([]any) {
			if c := x.(map[string]any); c["name"] == nil && c["userContextId"].(float64) <= 4 {
				delete(c, "l10nId")
			}
		}
	}
	renamed, deleted := map[string]bool{}, map[string]bool{}
	forgot := false   // after that a container renamed meanwhile cannot be known again: it is there twice, data intact
	removed := false  // the owner put another version over the current one: containers can be gone
	stripped := false // an older version that merged two containers by number and lost the ids: the list can lose one
	var versions []string
	lid := d[0].m.LogicalID
	// what a computer's own older version did to a login: under another name, or without a list entry
	mixed, lost := map[string]bool{}, map[string]bool{}
	// what a step of an older version itself did, in its own list or in the newest version: the container that stood
	// where another one stands now (pair), and the ones it removed (gone)
	pair, gone := map[[2]string]bool{}, map[string]bool{}
	listed := func(x *fzDev) map[string]string {
		out := map[string]string{}
		if doc, raw := ctRead(t, x); raw != nil {
			for _, c := range doc.Identities {
				out[fmt.Sprint("own ", c.ID)] = of[called(c.ID, c.Name, c.L10n)]
			}
		}
		if h := ms.heads[lid+"/common"]; h != "" {
			_, _, man, err := x.e.LoadHeadManifest(ctx, lid, "common", h)
			if err != nil {
				t.Fatal(err)
			}
			head, err := x.e.manifestContainers(ctx, man)
			if err != nil {
				t.Fatal(err)
			}
			if head != nil {
				for _, n := range head.Numbers() {
					var c struct {
						Name string
						L10n string `json:"l10nId"`
					}
					_ = json.Unmarshal(head.Entry(n), &c)
					out[fmt.Sprint("head ", n)] = of[called(n, c.Name, c.L10n)]
				}
			}
		}
		return out
	}
	check := func() {
		t.Helper()
		for i, x := range d {
			doc, _ := ctRead(t, x)
			at := map[string]string{}
			for _, c := range doc.Identities {
				at[fmt.Sprintf("^userContextId=%d", c.ID)] = of[called(c.ID, c.Name, c.L10n)]
				if b, _ := os.ReadFile(filepath.Join(x.m.Path, "containers.json")); bytes.Contains(b, []byte("foxsync")) && !old && !b7 {
					t.Fatalf("computer %s: the browser's file has foxsync's fields\n%s", fzDev2Name(i), strings.Join(history, "\n"))
				}
			}
			for k, tag := range ctCookies(t, x, "") {
				n, _, _ := strings.Cut(k, " ")
				now, listed := at[n]
				key := fmt.Sprint(i, k)
				if x.e.plainContainers { // the old version merges by number: its own computer is not protected
					if !listed {
						lost[key] = true
					} else if now != tag {
						mixed[key] = true
					}
					continue
				}
				// never under another container's name; without a list entry only after a deletion, a replaced version or
				// an older version that lost the ids (the data stays, and no later container may get its number)
				if now != tag && !mixed[key] && !lost[key] && !(listed && pair[[2]string{tag, now}] || !listed && gone[tag]) && (listed || !removed && !stripped && !deleted[tag]) {
					t.Fatalf("computer %s: the data of %s is under %s, which is %q\n%s", fzDev2Name(i), tag, n, at[n], strings.Join(history, "\n"))
				}
			}
		}
	}
	// untouched runs a foxsync action: the cookie database keeps its bytes
	untouched := func(x *fzDev, fn func()) {
		t.Helper()
		p := filepath.Join(x.m.Path, "cookies.sqlite")
		was, _ := os.ReadFile(p)
		fn()
		if now, _ := os.ReadFile(p); !bytes.Equal(was, now) {
			t.Fatalf("foxsync changed cookies.sqlite\n%s", strings.Join(history, "\n"))
		}
		if h := ms.heads[lid+"/common"]; len(versions) == 0 || versions[len(versions)-1] != h {
			versions = append(versions, h)
		}
	}
	sync := func(x *fzDev) {
		t.Helper()
		if o := x.e.SyncProfile(ctx, x.m); o.Err != nil || o.Conflict != nil {
			t.Fatalf("sync: %v %v\n%s", o.Err, o.Conflict, strings.Join(history, "\n"))
		}
	}
	login := func(x *fzDev, id int64, tag string) {
		serial++
		ctCookies(t, x, `INSERT INTO moz_cookies (originAttributes, name, value) VALUES (?,?,?)`, fmt.Sprintf("^userContextId=%d", id), fmt.Sprint("c", serial), tag)
	}
	// note records what a step of an older version did (was: listed before it; nil: not an older version)
	note := func(x *fzDev, was map[string]string) {
		if was == nil {
			return
		}
		now := listed(x)
		for _, side := range []string{"own ", "head "} {
			still := map[string]bool{}
			for k, tag := range now {
				if strings.HasPrefix(k, side) {
					still[tag] = true
				}
			}
			for k, tag := range was {
				if !strings.HasPrefix(k, side) || still[tag] {
					continue
				}
				gone[tag] = true
				if now[k] != "" && now[k] != tag {
					pair[[2]string{tag, now[k]}] = true
				}
			}
		}
	}
	// often, what a normal update from such a version looks like: two computers have each made a container of their own,
	// and are updated one after the other
	if b7 && pick.Intn(3) > 0 {
		order := pick.Perm(3)
		first, second := order[0], order[1]
		add := func(k int) {
			x := d[k]
			doc, raw := ctRead(t, x)
			serial++
			tag := fmt.Sprint("t", serial)
			made[tag], of["n"+tag] = true, tag
			raw["identities"] = append(raw["identities"].([]any), map[string]any{"userContextId": doc.Last + 1, "name": "n" + tag, "tag": tag})
			raw["lastUserContextId"] = doc.Last + 1
			asFirefox(k, raw)
			ctWrite(t, x, raw)
			login(x, doc.Last+1, tag)
		}
		step := func(k int) {
			var was map[string]string
			if d[k].e.plainContainers {
				was = listed(d[k])
			}
			untouched(d[k], func() { sync(d[k]) })
			note(d[k], was)
			check()
		}
		add(first)
		add(second)
		history = append(history, fmt.Sprintf("start: %s and %s each make one, %s is updated first", fzDev2Name(first), fzDev2Name(second), fzDev2Name(first)))
		if !(first == 2 && old) {
			d[first].e.plainContainers = false
		}
		step(first)
		if pick.Intn(2) == 0 {
			step(second)
			step(first)
		}
		if !(second == 2 && old) {
			d[second].e.plainContainers = false
		}
		step(second)
		step(first)
	}
	var updateAt [4]int
	if b7 {
		for i := range updateAt {
			updateAt[i] = r.Intn(12)
		}
	}
	for step := range 60 {
		for i, x := range d {
			if b7 && !(i == 2 && old) && step >= updateAt[i] {
				x.e.plainContainers = false
			}
		}
		i := r.Intn(4)
		x := d[i]
		op := []string{"make", "make", "rename", "login", "sync", "sync", "sync", "sync", "open", "close", "forget", "lostanswer", "uselocal", "restoreold", "failrestore", "delete", "strip", "damage", "startover", "startduring", "status"}[r.Intn(21)]
		history = append(history, fmt.Sprintf("%d %s %s", step, fzDev2Name(i), op))
		if step >= 30 && !is162[upgraded] && i%3 == upgraded && !d[upgraded].open && (upgraded != 0 || !d[3].open) {
			is162[upgraded] = true
			for _, k := range []int{upgraded, 3} {
				if k%3 == upgraded {
					_, raw := ctRead(t, d[k])
					asFirefox(k, raw)
					ctWrite(t, d[k], raw)
				}
			}
		}
		doc, raw := ctRead(t, x)
		ids := raw["identities"].([]any)
		if len(ids) == 0 && (op == "rename" || op == "login" || op == "delete") {
			continue
		}
		var was map[string]string
		if x.e.plainContainers {
			was = listed(x)
		}
		switch op {
		case "make": // as Firefox does it: the next number after the last one this profile used
			serial++
			tag := fmt.Sprint("t", serial)
			doc.Last = max(doc.Last, 5)
			raw["identities"] = append(ids, map[string]any{"userContextId": doc.Last + 1, "name": "n" + tag, "tag": tag})
			raw["lastUserContextId"] = doc.Last + 1
			asFirefox(i, raw)
			ctWrite(t, x, raw)
			login(x, doc.Last+1, tag)
			made[tag] = true
			of["n"+tag] = tag
		case "rename":
			c := ids[r.Intn(len(ids))].(map[string]any)
			serial++
			tag := of[entryName(c)]
			c["name"] = fmt.Sprint("r", serial)
			delete(c, "l10nId")
			of[fmt.Sprint("r", serial)], renamed[tag] = tag, true
			ctWrite(t, x, raw)
		case "login":
			c := doc.Identities[r.Intn(len(doc.Identities))]
			login(x, c.ID, of[called(c.ID, c.Name, c.L10n)])
		case "delete": // as Firefox does it: with its data
			if k := r.Intn(len(ids)); r.Intn(2) == 0 && len(ids) > 1 {
				c := ids[k].(map[string]any)
				deleted[of[entryName(c)]] = true
				ctCookies(t, x, `DELETE FROM moz_cookies WHERE originAttributes=?`, fmt.Sprintf("^userContextId=%d", int64(c["userContextId"].(float64))))
				raw["identities"] = append(ids[:k:k], ids[k+1:]...)
				ctWrite(t, x, raw)
			}
		case "strip": // the old version's computer loses foxsync's fields
			if x.e.plainContainers && !x.open {
				stripped = true
				for _, c := range ids {
					delete(c.(map[string]any), "foxsyncId")
					delete(c.(map[string]any), "foxsyncName")
				}
				ctWrite(t, x, raw)
			}
		case "sync":
			untouched(x, func() { sync(x) })
		case "lostanswer": // a sync whose commit is stored but never answered
			drop.Store(true)
			untouched(x, func() { _ = x.e.SyncProfile(ctx, x.m) })
			drop.Store(false)
		case "uselocal": // rare: it throws away what only the server has
			if r.Intn(3) == 0 {
				removed = true
				untouched(x, func() {
					only, cfg := *x.e, *x.e.Cfg
					cfg.Mappings = []state.Mapping{x.m} // computer A has two copies linked: this one
					only.Cfg = &cfg
					if _, err := only.UseLocal(ctx, lid); err != nil {
						t.Fatalf("use local: %v\n%s", err, strings.Join(history, "\n"))
					}
				})
			}
		case "restoreold":
			if !x.open && len(versions) > 0 && r.Intn(3) == 0 {
				removed = true
				untouched(x, func() {
					if _, err := x.e.RestoreProfile(ctx, x.m, RestoreOpts{Snapshot: versions[r.Intn(len(versions))]}); err != nil {
						t.Fatalf("restore old: %v\n%s", err, strings.Join(history, "\n"))
					}
				})
			}
		case "failrestore": // chrome/ cannot be written, so the apply fails part-way
			if !x.open {
				dir := filepath.Join(x.m.Path, "chrome")
				_ = os.RemoveAll(dir)
				if err := os.WriteFile(dir, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				untouched(x, func() { _, _ = x.e.RestoreProfile(ctx, x.m, RestoreOpts{}) })
				_ = os.RemoveAll(dir)
			}
		case "open":
			if !x.open {
				x.release, x.open = holdProfileOpen(t, x.m.Path), true
			}
		case "close":
			if x.open {
				x.release()
				x.open = false
			}
		case "damage", "startover": // containers.json is damaged or emptied; Firefox then starts its list over
			if x.e.plainContainers || x.open {
				break
			}
			untouched(x, func() { sync(x) }) // the daemon had seen the last change
			if op == "damage" {
				bad := []string{"", "<<garbage", `{"version":5,"identities":[{"userContextId":1,"na`, `{"version":5,"identities":null}`}[r.Intn(4)]
				if err := os.WriteFile(filepath.Join(x.m.Path, "containers.json"), []byte(bad), 0o600); err != nil {
					t.Fatal(err)
				}
				untouched(x, func() { sync(x) })
			}
			ctCookies(t, x, `DELETE FROM moz_cookies`) // Firefox clears the data of every container with it
			if err := os.WriteFile(filepath.Join(x.m.Path, "containers.json"), []byte(list(5, firefox(i))), 0o600); err != nil {
				t.Fatal(err)
			}
			for k := range r.Intn(3) { // the owner makes containers again before foxsync looks
				serial++
				tag := fmt.Sprint("t", serial)
				_, raw := ctRead(t, x)
				raw["identities"] = append(raw["identities"].([]any), map[string]any{"userContextId": 6 + k, "name": "n" + tag, "tag": tag})
				raw["lastUserContextId"] = 6 + k
				ctWrite(t, x, raw)
				asFirefox(i, raw)
				ctWrite(t, x, raw)
				login(x, int64(6+k), tag)
				made[tag], of["n"+tag] = true, tag
			}
			untouched(x, func() { sync(x) })
		case "startduring": // the browser starts while a snapshot is being applied
			if !x.open {
				var release func()
				starting = func() { release = holdProfileOpen(t, x.m.Path) }
				startAfter.Store(int64(1 + r.Intn(12)))
				untouched(x, func() {
					if _, err := x.e.RestoreProfile(ctx, x.m, RestoreOpts{}); err != nil && !errors.As(err, new(*ErrInUse)) {
						t.Fatalf("apply: %v\n%s", err, strings.Join(history, "\n"))
					}
				})
				startAfter.Store(0)
				if release != nil {
					x.release, x.open = release, true
				}
			}
		case "status": // status --changes, at any time
			untouched(x, func() {
				was, _ := x.e.St.Folded(x.m.Key(), containersRecord)
				if _, err := x.e.StatusProfile(ctx, x.m, true); err != nil {
					t.Fatalf("status: %v\n%s", err, strings.Join(history, "\n"))
				}
				if now, _ := x.e.St.Folded(x.m.Key(), containersRecord); !reflect.DeepEqual(was, now) {
					t.Fatalf("status changed the records\n%s", strings.Join(history, "\n"))
				}
			})
		case "forget": // the records of merges made with the browser open are lost
			forgot = true
			x.e.St.DropFoldedAll(x.m.Key())
		}
		if op != "delete" && op != "rename" {
			note(x, was)
		}
		for j, y := range d {
			if y.open {
				continue
			}
			if y.e.plainContainers { // its Firefox runs now and then and writes its own form
				if firefox(j) {
					_, raw := ctRead(t, y)
					asFirefox(j, raw)
					ctWrite(t, y, raw)
				}
				continue
			}
			if b7 {
				continue
			}
			// an updated computer's list stays in the form its Firefox knows, until that Firefox is upgraded
			want := 5
			if firefox(j) {
				want = 9
			}
			doc, raw := ctRead(t, y)
			for _, x := range raw["identities"].([]any) {
				c := x.(map[string]any)
				_, l10n := c["l10nId"]
				if doc.Version != want || c["name"] == nil && c["userContextId"].(float64) <= 4 && l10n == firefox(j) {
					t.Fatalf("computer %s: version %d, %v, Firefox 162: %v\n%s", fzDev2Name(j), doc.Version, c, firefox(j), strings.Join(history, "\n"))
				}
			}
		}
		check()
	}
	for _, x := range d {
		if x.open {
			x.release()
		}
	}
	for range 3 {
		for _, x := range d {
			untouched(x, func() { sync(x) })
			check()
		}
	}
	// and then it is quiet: nothing more is committed
	quiet := ms.n
	for _, x := range d {
		sync(x)
	}
	if ms.n != quiet {
		t.Errorf("%d more commits after everything had synced", ms.n-quiet)
	}
	var first string
	for i, x := range d {
		doc, _ := ctRead(t, x)
		var have []string
		english := map[string]bool{"Personal": true, "Work": true, "Banking": true, "Shopping": true}
		seen := map[string]int{}
		for _, c := range doc.Identities {
			show := c.Name // every computer has its own numbers
			if english[c.Name] || c.Name == "" {
				show = "own " + of[called(c.ID, c.Name, c.L10n)] // which of Firefox's four it is
			}
			have = append(have, show)
			seen[of[called(c.ID, c.Name, c.L10n)]]++
		}
		slices.Sort(have)
		if i == 0 {
			first = strings.Join(have, " ")
		} else if got := strings.Join(have, " "); got != first {
			t.Errorf("computer %s ends with %s, A with %s", fzDev2Name(i), got, first)
		}
		for tag := range made {
			// one too many only when nothing can tell: a lost record, an old version or the update from one (no record yet),
			// together with a rename, a deletion elsewhere or a replaced version
			// an older version that stays in the group and puts this one's name on another by number leaves a second one
			over := false
			for p := range pair {
				over = over || old && p[1] == tag
			}
			if seen[tag] == 0 && !removed && !stripped && !deleted[tag] && !gone[tag] && !old || seen[tag] > 1 && !(over && seen[tag] == 2) && !(forgot && (renamed[tag] || removed || deleted[tag]) || (old || b7) && (renamed[tag] || removed || forgot)) {
				t.Errorf("computer %s: container %s is there %d times (forgot %v removed %v renamed %v old %v): %v", fzDev2Name(i), tag, seen[tag], forgot, removed, renamed[tag], old, have)
			}
		}
	}
	if t.Failed() {
		t.Log(strings.Join(history, "\n"))
	}
}
