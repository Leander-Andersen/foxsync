package cdc

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"github.com/klauspost/compress/zstd"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// Reproduces the PF-6 measurement: a ~50 MB SQLite database, a few inserts and one update, then
// VACUUM INTO (which renumbers pages), and the share of chunks that differ between the two copies.
// Gated: FOXSYNC_CDCSTATS=1 go test ./internal/cdc -run Measure -v
func TestMeasureSQLiteChurn(t *testing.T) {
	if os.Getenv("FOXSYNC_CDCSTATS") == "" {
		t.Skip("set FOXSYNC_CDCSTATS=1")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "p.sqlite")
	db, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := rand.New(rand.NewSource(5))
	must := func(q string, a ...any) {
		if _, err := db.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	must("CREATE TABLE places (id INTEGER PRIMARY KEY, url TEXT, title TEXT, visits INTEGER, frec INTEGER, guid TEXT)")
	must("CREATE INDEX places_url ON places(url)")
	must("CREATE TABLE visits (id INTEGER PRIMARY KEY, place INTEGER, t INTEGER, kind INTEGER)")
	word := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte('a' + r.Intn(26))
		}
		return string(b)
	}
	tx, _ := db.Begin()
	for i := 0; i < 90000; i++ {
		tx.Exec("INSERT INTO places (url,title,visits,frec,guid) VALUES (?,?,?,?,?)",
			"https://"+word(8)+".example.org/"+word(24)+"/"+word(12), word(40), r.Intn(50), r.Intn(10000), word(12))
	}
	for i := 0; i < 250000; i++ {
		tx.Exec("INSERT INTO visits (place,t,kind) VALUES (?,?,?)", r.Intn(90000)+1, 1.7e9+r.Intn(1e7), r.Intn(8))
	}
	tx.Commit()
	vac := func(name string) []byte {
		out := filepath.Join(dir, name)
		must("VACUUM INTO ?", out)
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	scen := 0
	run := func(title string, mutate func()) {
		scen++
		before := vac(fmt.Sprintf("a%d.sqlite", scen))
		mutate()
		after := vac(fmt.Sprintf("b%d.sqlite", scen))
		fmt.Printf("\n%s (database %.1f MiB)\n", title, float64(len(after))/(1<<20))
		measure(before, after)
	}
	run("A. review scenario: 30 new places (random url index keys) + 30 visits + 1 update", func() {
		for i := 0; i < 30; i++ {
			must("INSERT INTO places (url,title,visits,frec,guid) VALUES (?,?,?,?,?)", "https://new"+word(8)+".example.org/"+word(20), word(30), 1, 100, word(12))
			must("INSERT INTO visits (place,t,kind) VALUES (?,?,?)", r.Intn(90000)+1, 1.7e9+1e7+i, 1)
		}
		must("UPDATE places SET visits = visits + 1 WHERE id = 4242")
	})
	run("B. 200 new visits only (append-only table, no new URLs)", func() {
		for i := 0; i < 200; i++ {
			must("INSERT INTO visits (place,t,kind) VALUES (?,?,?)", r.Intn(90000)+1, 1.8e9+int64(i), 1)
		}
	})
	run("C. 300 frecency updates (same-size, in place)", func() {
		for i := 0; i < 300; i++ {
			must("UPDATE places SET frec = frec + 1 WHERE id = ?", r.Intn(90000)+1)
		}
	})
}

func measure(before, after []byte) {
	ids := func(b []byte, sizes []int) (map[[32]byte]int, int) {
		m := map[[32]byte]int{}
		for _, n := range sizes {
			m[sha256.Sum256(b[:n])] += n
			b = b[n:]
		}
		return m, len(sizes)
	}
	fixed := fixedSizes
	report := func(name string, sz func(b []byte) []int) {
		a, na := ids(before, sz(before))
		b, nb := ids(after, sz(after))
		changed, changedBytes := 0, 0
		for k, n := range b {
			if _, ok := a[k]; !ok {
				changed++
				changedBytes += n
			}
		}
		fmt.Printf("%-22s %4d -> %4d chunks, %4d changed (%5.1f%% of chunks), %6.1f MiB to upload (%5.1f%% of bytes)\n",
			name, na, nb, changed, 100*float64(changed)/float64(nb), float64(changedBytes)/(1<<20), 100*float64(changedBytes)/float64(len(after)))
	}
	report("fixed 8 MiB (0.7.x)", func(b []byte) []int { return fixed(b, 8<<20) })
	report("fixed 1 MiB", func(b []byte) []int { return fixed(b, 1<<20) })
	report("fixed 256 KiB", func(b []byte) []int { return fixed(b, 256<<10) })
	report("FastCDC 64K/256K/2M (now)", Sizes)
	comp := func(name string, sz []int) {
		enc, _ := zstd.NewWriter(nil)
		total := 0
		for _, n := range sz {
			total += len(enc.EncodeAll(after[:n], nil))
			after = after[n:]
		}
		fmt.Printf("  compressed total with %-24s %.2f MiB\n", name, float64(total)/(1<<20))
	}
	full := after
	comp("fixed 8 MiB", fixedSizes(full, 8<<20))
	after = full
	comp("FastCDC 64K/256K/2M (now)", Sizes(full))
	after = full
	comp("FastCDC 64K/256K/2M", sizesP(full, 64<<10, 18, 2<<20))
	after = full
	for _, c := range []struct{ min, bits, max int }{{64 << 10, 18, 2 << 20}, {128 << 10, 19, 4 << 20}, {64 << 10, 20, 8 << 20}} {
		report(fmt.Sprintf("FastCDC %dK/%dK/%dK", c.min>>10, (1<<c.bits)>>10, c.max>>10), func(b []byte) []int { return sizesP(b, c.min, c.bits, c.max) })
	}
}

// sizesP is Cut/Sizes with other parameters, to compare chunk sizes.
func sizesP(b []byte, minS, bits, maxS int) []int {
	avg := 1 << bits
	mS := ^uint64(0) << (64 - (bits + 2))
	mL := ^uint64(0) << (64 - (bits - 2))
	var out []int
	for len(b) > 0 {
		n := len(b)
		cut := n
		if n > minS {
			n = min(n, maxS)
			cut = n
			norm := min(avg, n)
			var fp uint64
			i := minS
			found := false
			for ; i < norm && !found; i++ {
				fp = (fp << 1) + gear[b[i]]
				if fp&mS == 0 {
					cut, found = i+1, true
				}
			}
			for ; i < n && !found; i++ {
				fp = (fp << 1) + gear[b[i]]
				if fp&mL == 0 {
					cut, found = i+1, true
				}
			}
		}
		out = append(out, cut)
		b = b[cut:]
	}
	return out
}

func fixedSizes(b []byte, n int) []int {
	var s []int
	for len(b) > 0 {
		k := min(n, len(b))
		s = append(s, k)
		b = b[k:]
	}
	return s
}
