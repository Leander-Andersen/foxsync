package snapshot

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/snappy"
)

const idbUUID = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"

// cloneValue is a stored value: the header of that version and a body that does not compress.
func cloneValue(version byte, size int) []byte {
	b := make([]byte, 8+size)
	copy(b, []byte{3, 0, version, 0, 0, 0, 0xf1, 0xff})
	rand.New(rand.NewSource(int64(size))).Read(b[8:])
	return b
}

// framed is a value file as Firefox writes it: chunks of 64 KiB, checksums without CRC32C's final inversion.
func framed(plain []byte) []byte {
	out := []byte(framedMagic)
	for len(plain) > 0 {
		part := plain[:min(len(plain), 1<<16)]
		plain = plain[len(part):]
		block := snappy.Encode(nil, part)
		out = binary.LittleEndian.AppendUint32(out, uint32(len(block)+4)<<8)
		out = binary.LittleEndian.AppendUint32(out, maskedCRC(part, true))
		out = append(out, block...)
	}
	return out
}

func unframed(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(b, []byte(framedMagic)) {
		t.Fatal(err)
	}
	var out []byte
	for b = b[len(framedMagic):]; len(b) > 0; {
		n := int(binary.LittleEndian.Uint32(b) >> 8)
		plain, err := snappy.Decode(nil, b[8:4+n])
		if err != nil || b[0] != 0 || binary.LittleEndian.Uint32(b[4:]) != maskedCRC(plain, true) {
			t.Fatal("damaged chunk", err)
		}
		out, b = append(out, plain...), b[4+n:]
	}
	return out
}

// The checksum is the one of files Firefox wrote.
func TestMaskedCRC(t *testing.T) {
	// CRC32C of "123456789" is 0xe3069283; Firefox leaves out the final inversion
	unmask := func(m uint32) uint32 { c := m - 0xa282ead8; return c<<15 | c>>17 }
	if a, b := unmask(maskedCRC([]byte("123456789"), false)), unmask(maskedCRC([]byte("123456789"), true)); a != 0xe3069283 || b != ^uint32(0xe3069283) {
		t.Fatalf("%x %x", a, b)
	}
}

// makeIDB writes a database as Firefox lays it out, with a small value, a large one in file 2 and a blob in file 1.
// The blob looks like a large value: only file_ids tells them apart.
func makeIDB(t *testing.T, profile string, layout int, version byte, small []byte) (db string) {
	t.Helper()
	dir := filepath.Join(profile, "storage", "default", "moz-extension+++"+idbUUID, "idb")
	db = filepath.Join(dir, "1.sqlite")
	if err := os.MkdirAll(filepath.Join(dir, "1.files"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(db)
	d, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if small == nil {
		small = snappy.Encode(nil, cloneValue(version, 100))
	}
	for _, q := range []struct {
		s    string
		args []any
	}{
		{`CREATE TABLE object_data(object_store_id INTEGER, key BLOB, index_data_values BLOB, file_ids TEXT, data BLOB, PRIMARY KEY(object_store_id, key)) WITHOUT ROWID`, nil},
		{`CREATE TABLE file(id INTEGER PRIMARY KEY, refcount INTEGER NOT NULL)`, nil},
		{`INSERT INTO file VALUES (1,1), (2,1)`, nil},
		{`INSERT INTO object_data VALUES (1, x'01', NULL, NULL, ?)`, []any{small}},
		{`INSERT INTO object_data VALUES (1, x'02', NULL, '1 .2', ?)`, []any{int64(1)<<32 | 1}},
		{`PRAGMA user_version=` + map[int]string{26: "416", 27: "432", 28: "448"}[layout], nil},
	} {
		if _, err := d.Exec(q.s, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	for name, b := range map[string][]byte{"1": framed(cloneValue(9, 50)), "2": framed(cloneValue(version, 200000))} {
		if err := os.WriteFile(filepath.Join(dir, "1.files", name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

// formOf is what an older browser cares about: layout, version of the small value, version of the large one.
func formOf(t *testing.T, db string) [3]int {
	t.Helper()
	d, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var uv int
	var data []byte
	if err := d.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT data FROM object_data WHERE key=x'01'`).Scan(&data); err != nil {
		t.Fatal(err)
	}
	plain, err := snappy.Decode(nil, data)
	if err != nil {
		return [3]int{uv >> 4, -1, -1}
	}
	big := unframed(t, strings.TrimSuffix(db, ".sqlite")+".files/2")
	return [3]int{uv >> 4, int(plain[2]), int(big[2])}
}

func fileFor(db string) func(string) string {
	return func(id string) string { return filepath.Join(strings.TrimSuffix(db, ".sqlite")+".files", id) }
}

func TestOlderIDB(t *testing.T) {
	db := makeIDB(t, t.TempDir(), 27, 9, nil)
	again := makeIDB(t, t.TempDir(), 27, 9, nil)
	blob, _ := os.ReadFile(fileFor(db)("1"))
	for _, p := range []string{db, again} {
		if changed, _, err := OlderIDB(p, fileFor(p)); !changed || err != nil {
			t.Fatal(changed, err)
		}
	}
	if got := formOf(t, db); got != [3]int{26, 0, 0} {
		t.Fatal(got)
	}
	for _, id := range []string{"", "2"} {
		a, b := db, again
		if id != "" {
			a, b = fileFor(db)(id), fileFor(again)(id)
		}
		x, _ := os.ReadFile(a)
		y, _ := os.ReadFile(b)
		if !bytes.Equal(x, y) {
			t.Fatal("not deterministic:", id)
		}
	}
	want := cloneValue(0, 200000)
	if !bytes.Equal(unframed(t, fileFor(db)("2")), want) {
		t.Fatal("the large value changed in more than its version")
	}
	if now, _ := os.ReadFile(fileFor(db)("1")); !bytes.Equal(now, blob) {
		t.Fatal("a blob was changed")
	}
	if changed, _, err := OlderIDB(db, fileFor(db)); changed || err != nil {
		t.Fatal("the older form was changed again", err)
	}
}

func TestOlderIDBLeavesWhatItDoesNotKnow(t *testing.T) {
	for name, c := range map[string]struct {
		layout  int
		version byte
		small   []byte
		newer   bool
	}{
		"a newer layout":        {28, 9, nil, true},
		"a newer value version": {27, 10, nil, true},
	} {
		db := makeIDB(t, t.TempDir(), c.layout, c.version, c.small)
		before, _ := os.ReadFile(db)
		big, _ := os.ReadFile(fileFor(db)("2"))
		changed, f, err := OlderIDB(db, fileFor(db))
		after, _ := os.ReadFile(db)
		bigAfter, _ := os.ReadFile(fileFor(db)("2"))
		if changed || err != nil || !bytes.Equal(before, after) || !bytes.Equal(big, bigAfter) || f.Newer() != c.newer {
			t.Error(name, changed, err, f, f.Newer())
		}
	}
}

// A value that is not understood stays as it is and holds nothing back: everything else is translated.
func TestOlderIDBTranslatesAroundAValueItDoesNotKnow(t *testing.T) {
	for name, small := range map[string][]byte{"damaged": []byte("\xff\xff\xff"), "no header": snappy.Encode(nil, []byte("something else"))} {
		db := makeIDB(t, t.TempDir(), 27, 9, small)
		changed, f, err := OlderIDB(db, fileFor(db))
		d, oerr := sql.Open("sqlite", db)
		if oerr != nil {
			t.Fatal(oerr)
		}
		var uv int
		var data []byte
		_ = d.QueryRow(`PRAGMA user_version`).Scan(&uv)
		_ = d.QueryRow(`SELECT data FROM object_data WHERE key=x'01'`).Scan(&data)
		d.Close()
		if !changed || err != nil || f.Newer() || uv>>4 != 26 || !bytes.Equal(data, small) || !bytes.Equal(unframed(t, fileFor(db)("2")), cloneValue(0, 200000)) {
			t.Error(name, changed, err, f, uv>>4)
		}
	}
}

// A literal of the compressed value may be copied from further on: the result must still differ in the version only.
func TestOlderBlockWithACopyOfTheHeader(t *testing.T) {
	plain := append(cloneValue(9, 0), bytes.Repeat(cloneValue(9, 0), 20)...)
	got, err := snappy.Decode(nil, olderBlock(snappy.Encode(nil, plain), plain))
	want := bytes.Clone(plain)
	want[2] = 0
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal(got, err)
	}
}

// Staging and applying take a database and its value files together; blobs stay byte for byte.
func TestDatabaseUnitIsStagedAndWrittenInTheOlderForm(t *testing.T) {
	src := t.TempDir()
	db := makeIDB(t, src, 27, 9, nil)
	rel := func(p string) string { r, _ := filepath.Rel(src, p); return filepath.ToSlash(r) }
	paths := []string{db, fileFor(db)("1"), fileFor(db)("2")}
	blob, _ := os.ReadFile(paths[1])

	stage, staged := t.TempDir(), map[string]*StagedFile{}
	for _, p := range paths {
		at := filepath.Join(stage, filepath.Base(p))
		if err := copyFile(p, at); err != nil {
			t.Fatal(err)
		}
		staged[rel(p)] = &StagedFile{StagePath: at, Plain: true}
	}
	if err := (&Staged{}).olderStorage(src, staged); err != nil {
		t.Fatal(err)
	}
	if big := staged[rel(paths[2])]; big.Plain || !bytes.Equal(unframed(t, big.StagePath), cloneValue(0, 200000)) {
		t.Fatal("the staged large value was not translated")
	}
	if b := staged[rel(paths[1])]; !b.Plain {
		t.Fatal("the blob was changed")
	}

	dst := t.TempDir()
	chunks := map[string][]byte{}
	var parts []idbPart
	for _, p := range paths {
		b, _ := os.ReadFile(p)
		chunks[p] = b
		to := filepath.Join(dst, filepath.FromSlash(rel(p)))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, idbPart{key: rel(p), rel: rel(p), dst: to, entry: FileEntry{Chunks: []string{p}, Size: int64(len(b)), Mode: 0o600}})
	}
	held, err := writeIDB(ApplyInput{ProfileDir: dst, Blob: func(id string) ([]byte, error) { return chunks[id], nil }}, parts)
	if held != nil || err != nil {
		t.Fatal(held, err)
	}
	if got := formOf(t, parts[0].dst); got != [3]int{26, 0, 0} {
		t.Fatal(got)
	}
	if b, _ := os.ReadFile(parts[1].dst); !bytes.Equal(b, blob) {
		t.Fatal("the blob was changed")
	}
}

// A rewritten value file keeps its size, and often its time too: it must be marked as changed all the same, or the index
// takes the live file for its bytes. Many rounds, since the times agree only now and then.
func TestRewrittenValueFileIsNeverPlain(t *testing.T) {
	src := t.TempDir()
	db := makeIDB(t, src, 27, 9, nil)
	paths := []string{db, fileFor(db)("1"), fileFor(db)("2")}
	for i := range 500 {
		stage, staged := t.TempDir(), map[string]*StagedFile{}
		var large *StagedFile
		for _, p := range paths {
			at := filepath.Join(stage, filepath.Base(p))
			if err := copyFile(p, at); err != nil {
				t.Fatal(err)
			}
			rel, _ := filepath.Rel(src, p)
			large = &StagedFile{StagePath: at, Plain: true}
			staged[filepath.ToSlash(rel)] = large
		}
		if err := (&Staged{}).olderStorage(src, staged); err != nil {
			t.Fatal(err)
		}
		if large.Plain {
			t.Fatal("round", i, "the rewritten large value still counts as a plain copy")
		}
	}
}
