package engine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	mrand "math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"foxsync/internal/crypt"
)

// The speed test (DESIGN section 79): FOXSYNC_SPEED=<ms> go test ./internal/engine -run TestSpeed -v
//
// Two computers and the in-memory server, which answers every request <ms> milliseconds late (a piece that is uploaded
// one by one costs twice that, for the Worker's database work). It prints, per situation, the elapsed time and what was
// waited for: requests of each kind, their bytes and the time during which at least one of them was running. The rest is
// this computer's own work. TMPDIR chooses the disk.

type speedLog struct {
	mu    sync.Mutex
	kinds map[string]*speedKind
	all   speedKind
}

type speedKind struct {
	n, bytes, running int
	busy              time.Duration
	since             time.Time
}

func (k *speedKind) start() {
	if k.running++; k.running == 1 {
		k.since = time.Now()
	}
	k.n++
}

func (k *speedKind) stop(b int) {
	k.bytes += b
	if k.running--; k.running == 0 {
		k.busy += time.Since(k.since)
	}
}

type countingWriter struct {
	http.ResponseWriter
	n int
}

func (c *countingWriter) Write(b []byte) (int, error) {
	c.n += len(b)
	return c.ResponseWriter.Write(b)
}

func (l *speedLog) wrap(h http.Handler, delay time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, d := r.URL.Path, delay
		kind := "other"
		switch {
		case p == "/api/blobs/get" || p == "/api/blobs/put":
			// storage of six pieces at a time
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			n := bytes.Count(b, []byte(`","`)) + 1
			if kind = "bundle GET"; p == "/api/blobs/put" {
				kind, n = "bundle PUT", 0
				for c := b; len(c) >= 36; n++ {
					c = c[36+binary.BigEndian.Uint32(c[32:]):]
				}
			}
			d += time.Duration((n+5)/6) * delay / 2
		case strings.HasPrefix(p, "/api/blobs/") && p != "/api/blobs/check":
			if kind = "piece " + r.Method; r.Method == "PUT" {
				d *= 2
			}
		case strings.HasSuffix(p, "/head"):
			kind = "head"
		}
		l.mu.Lock()
		if l.kinds[kind] == nil {
			l.kinds[kind] = &speedKind{}
		}
		k := l.kinds[kind]
		k.start()
		l.all.start()
		l.mu.Unlock()
		time.Sleep(d)
		cw := &countingWriter{ResponseWriter: w}
		h.ServeHTTP(cw, r)
		l.mu.Lock()
		k.stop(cw.n + int(max(0, r.ContentLength)))
		l.all.stop(0)
		l.mu.Unlock()
	})
}

func speedText(r *mrand.Rand, n int) []byte {
	words := []string{"https://", "example", ".org/", "filter", "##", "||ads.", "^$third-party", "\n", "domain=", "script", "cdn", "tracker", "/path/", "?q="}
	var b bytes.Buffer
	for b.Len() < n {
		b.WriteString(words[r.Intn(len(words))])
		if r.Intn(4) == 0 {
			fmt.Fprintf(&b, "%x", r.Int63())
		}
	}
	return b.Bytes()[:n]
}

const speedUUID = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"

func speedDB(dir string) string {
	return filepath.Join(dir, "storage/default/moz-extension+++"+speedUUID+"^userContextId=4294967295/idb/3647222921wleabcEoxlt-eengsairo.sqlite")
}

// speedProfile: add-on packages that do not compress (60 MB in 12 files), an add-on database (60 MB) and 300 small files.
func speedProfile(t *testing.T, dir string) {
	r := mrand.New(mrand.NewSource(1))
	w := func(rel string, b []byte) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var addons []string
	for i := range 12 {
		id := fmt.Sprintf("a%d@example.org", i)
		b := make([]byte, 5<<20)
		r.Read(b)
		w("extensions/"+id+".xpi", append([]byte("PK-not-really-a-zip"), b...))
		addons = append(addons, fmt.Sprintf(`{"id":%q,"location":"app-profile","version":"1.0","active":true,"path":%q}`, id, dir+"/extensions/"+id+".xpi"))
	}
	w("extensions.json", []byte(`{"schemaVersion":37,"addons":[`+strings.Join(addons, ",")+`]}`))
	w("prefs.js", []byte(`user_pref("extensions.webextensions.uuids", "{\"a0@example.org\":\"`+speedUUID+`\"}");`+"\n"+`user_pref("browser.startup.homepage", "https://example.org");`+"\n"))
	for i := range 300 {
		w(fmt.Sprintf("chrome/f%03d.css", i), speedText(r, 2000+r.Intn(20000)))
	}
	w("storage/default/moz-extension+++"+speedUUID+"^userContextId=4294967295/idb/.keep", nil)
	os.Remove(filepath.Join(filepath.Dir(speedDB(dir)), ".keep"))
	db, err := sql.Open("sqlite", "file:"+speedDB(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, k TEXT, v BLOB)`)
	tx, _ := db.Begin()
	for i := range 6000 {
		if _, err := tx.Exec(`INSERT INTO t (k, v) VALUES (?, ?)`, fmt.Sprintf("key-%d", i), speedText(r, 10000)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestSpeed(t *testing.T) {
	ms, err := strconv.Atoi(os.Getenv("FOXSYNC_SPEED"))
	if err != nil {
		t.Skip("set FOXSYNC_SPEED to the milliseconds a request takes")
	}
	ctx := context.Background()
	mk, _ := crypt.NewMasterKey()
	keys, _ := crypt.DeriveKeys(mk)
	mem := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}, bundles: os.Getenv("FOXSYNC_SPEED_OLD") == ""}
	l := &speedLog{kinds: map[string]*speedKind{}}
	srv := httptest.NewServer(l.wrap(mem.handler(t), time.Duration(ms)*time.Millisecond))
	defer srv.Close()
	a, ma := newDevice(t, srv, keys, "A")
	b, mb := newDevice(t, srv, keys, "B")
	speedProfile(t, ma.Path)
	defer func(n int) { localTransfers = n }(localTransfers)
	localTransfers = MaxTransfers / 2 // the test server stands for a far one
	run := func(what string, f func() error) {
		l.mu.Lock()
		clear(l.kinds)
		l.all = speedKind{}
		l.mu.Unlock()
		stop := watchWork()
		t0 := time.Now()
		if err := f(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		total := time.Since(t0)
		defer func() { t.Log(stop()) }()
		l.mu.Lock()
		defer l.mu.Unlock()
		line := fmt.Sprintf("%-34s %6.2f s  own work %5.2f s", what, total.Seconds(), (total - l.all.busy).Seconds())
		for _, k := range []string{"piece PUT", "piece GET", "bundle PUT", "bundle GET", "head", "other"} {
			if v := l.kinds[k]; v != nil {
				line += fmt.Sprintf(" | %s %d, %.1f MB, %.2f s", k, v.n, float64(v.bytes)/1e6, v.busy.Seconds())
			}
		}
		t.Log(line)
	}
	run("first upload", func() error { return a.SyncProfile(ctx, ma).Err })
	run("first download", func() error { _, err := b.RestoreProfile(ctx, mb, RestoreOpts{}); return err })
	run("nothing changed", func() error { return b.SyncProfile(ctx, mb).Err })
	time.Sleep(2100 * time.Millisecond) // a file saved within 2 s of a stage is not trusted by the index
	db, _ := sql.Open("sqlite", "file:"+speedDB(ma.Path))
	db.Exec(`UPDATE t SET v = ? WHERE id BETWEEN 3000 AND 3010`, speedText(mrand.New(mrand.NewSource(9)), 10000))
	db.Close()
	run("small change, sending", func() error { return a.SyncProfile(ctx, ma).Err })
	run("small change, receiving", func() error {
		o := b.SyncProfile(ctx, mb)
		if o.Err == nil && o.Applied == nil {
			return fmt.Errorf("nothing was applied: %+v", o)
		}
		return o.Err
	})
	time.Sleep(2100 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(ma.Path, "chrome", "userChrome.css"), []byte("/* one line */"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("one line, sending", func() error { return a.SyncProfile(ctx, ma).Err })
	run("one line, receiving", func() error { return b.SyncProfile(ctx, mb).Err })
}

// watchWork says where the sync itself (not its helpers) spends the time: it looks at the test's goroutine every few
// milliseconds. FOXSYNC_SPEED_WHERE is the number of calls to show of each place, counted from the sync.
func watchWork() func() string {
	depth, _ := strconv.Atoi(os.Getenv("FOXSYNC_SPEED_WHERE"))
	if depth == 0 {
		return func() string { return "" }
	}
	end, done := make(chan struct{}), make(chan struct{})
	seen, total := map[string]int{}, 0
	go func() {
		defer close(done)
		buf := make([]byte, 4<<20)
		for {
			select {
			case <-end:
				return
			case <-time.After(4 * time.Millisecond):
			}
			for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
				if !strings.Contains(g, "engine.TestSpeed(") {
					continue
				}
				var calls []string
				for _, line := range strings.Split(g, "\n") {
					if i := strings.LastIndex(line, "("); i > 0 && strings.HasPrefix(line, "foxsync/internal/") && !strings.Contains(line, "TestSpeed") {
						calls = append(calls, strings.TrimPrefix(line[:i], "foxsync/internal/"))
					}
				}
				slices.Reverse(calls)
				seen[strings.Join(calls[:min(depth, len(calls))], " > ")]++
				total++
			}
		}
	}()
	return func() string {
		close(end)
		<-done
		keys := slices.SortedFunc(maps.Keys(seen), func(a, b string) int { return seen[b] - seen[a] })
		out := ""
		for _, k := range keys[:min(14, len(keys))] {
			out += fmt.Sprintf("\n   %3d%%  %s", seen[k]*100/total, strings.ReplaceAll(k, "engine.(*Engine).", ""))
		}
		return out
	}
}
