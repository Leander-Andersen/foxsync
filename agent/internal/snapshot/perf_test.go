package snapshot

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"fmt"
	mrand "math/rand"
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

// synthetic profile: places.sqlite (~40 MB), extension IDB (~60 MB, semi-compressible),
// 3 xpis (~20 MB random), 300 small files.
var perfProfile string

func textish(r *mrand.Rand, n int) []byte {
	words := []string{"https://", "example", ".org/", "filter", "##", "||ads.", "^$third-party", "\n", "domain=", "script", "cdn", "tracker", "/path/", "?q=", "a", "b", "c"}
	var b bytes.Buffer
	for b.Len() < n {
		b.WriteString(words[r.Intn(len(words))])
		if r.Intn(8) == 0 {
			fmt.Fprintf(&b, "%x", r.Int63())
		}
	}
	return b.Bytes()[:n]
}

func mkdb(path string, rows, rowBytes int, seed int64) {
	os.MkdirAll(filepath.Dir(path), 0o755)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		panic(err)
	}
	defer db.Close()
	db.Exec(`PRAGMA journal_mode=WAL`)
	db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, k TEXT, v BLOB)`)
	r := mrand.New(mrand.NewSource(seed))
	tx, _ := db.Begin()
	st, _ := tx.Prepare(`INSERT INTO t (k, v) VALUES (?, ?)`)
	for i := 0; i < rows; i++ {
		st.Exec(fmt.Sprintf("key-%d", i), textish(r, rowBytes))
	}
	tx.Commit()
	db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
}

func buildPerfProfile(root string) string {
	dir := filepath.Join(root, "perf.default")
	w := func(rel string, b []byte) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, b, 0o600)
	}
	uuid := "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
	w("prefs.js", []byte(`user_pref("extensions.webextensions.uuids", "{\"a@b\":\"`+uuid+`\"}");
user_pref("browser.startup.homepage", "https://example.org");
`))
	w("extensions.json", []byte(`{"schemaVersion":37,"addons":[{"id":"a@b","location":"app-profile","version":"1.0","active":true,"path":"`+dir+`/extensions/a@b.xpi"}]}`))
	rnd := make([]byte, 20<<20)
	rand.Read(rnd)
	w("extensions/a@b.xpi", append(xpiBytesB(`{}`), rnd...))
	mkdb(filepath.Join(dir, "places.sqlite"), 200000, 200, 1)
	mkdb(filepath.Join(dir, "storage/default/moz-extension+++"+uuid+"^userContextId=4294967295/idb/3647222921wleabcEoxlt-eengsairo.sqlite"), 6000, 10000, 2)
	r := mrand.New(mrand.NewSource(3))
	for i := 0; i < 300; i++ {
		w(fmt.Sprintf("misc/f%03d.json", i), textish(r, 2000+r.Intn(20000)))
	}
	return dir
}

func xpiBytesB(manifest string) []byte { return []byte("PK-not-really-a-zip" + manifest) }

func TestMain(m *testing.M) {
	if os.Getenv("FOXSYNC_PERF") != "" {
		root := os.Getenv("FOXSYNC_PERF")
		perfProfile = filepath.Join(root, "perf.default")
		if _, err := os.Stat(perfProfile); err != nil {
			perfProfile = buildPerfProfile(root)
		}
	}
	os.Exit(m.Run())
}

func testKeys() *crypt.Keys {
	var mk crypt.MasterKey
	k, _ := crypt.DeriveKeys(mk)
	return k
}

// BenchmarkPushRoundIndexed: the same round with a file index from the previous round (PF-1), and
// the pure "nothing changed" stat walk that replaces it when no file changed.
func BenchmarkPushRoundIndexed(b *testing.B) {
	if perfProfile == "" {
		b.Skip("set FOXSYNC_PERF")
	}
	pol := policy.Embedded()
	k := testKeys()
	root := b.TempDir()
	st, err := StageWith(perfProfile, root, pol, StageOpts{})
	if err != nil {
		b.Fatal(err)
	}
	BuildLayer(st, "common", policy.Common, k)
	BuildLayer(st, "waterfox", policy.Native, k)
	idx := st.Index("bench")
	st.Cleanup()
	b.Run("partial", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			st, err := StageWith(perfProfile, root, pol, StageOpts{Index: idx})
			if err != nil {
				b.Fatal(err)
			}
			BuildLayer(st, "common", policy.Common, k)
			BuildLayer(st, "waterfox", policy.Native, k)
			st.Cleanup()
		}
	})
	b.Run("nothing-changed", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if !IndexUnchanged(perfProfile, pol, idx, false) {
				b.Fatal("expected unchanged (is the synthetic profile quiet?)")
			}
		}
	})
}

// BenchmarkPushRound models the CPU part of one push round on an unchanged profile: stage, then
// hash both layers. Set FOXSYNC_PERF to a directory holding (or receiving) the synthetic profile.
func BenchmarkPushRound(b *testing.B) {
	if perfProfile == "" {
		b.Skip("set FOXSYNC_PERF")
	}
	pol := policy.Embedded()
	k := testKeys()
	root := b.TempDir()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		st, err := StageWith(perfProfile, root, pol, StageOpts{})
		if err != nil {
			b.Fatal(err)
		}
		BuildLayer(st, "common", policy.Common, k)
		BuildLayer(st, "waterfox", policy.Native, k)
		st.Cleanup()
	}
}
