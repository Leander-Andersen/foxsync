package snapshot

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/klauspost/compress/snappy"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
)

// Firefox 161 raised the IndexedDB layout from 26 to 27. The tables are the same; only the header of a stored value
// differs: it names the structured clone version (9), where older browsers expect zeros and refuse the whole database.
// foxsync therefore syncs, and writes, the older form, which every version reads (DESIGN section 77).

const (
	idbLayoutOld   = 26
	idbLayoutNew   = 27
	cloneVersion   = 9
	framedMagic    = "\xff\x06\x00\x00sNaPpY"
	maxFramedChunk = 1 << 17 // the format allows 64 KiB of data per chunk
)

// IDBFormat says what an IndexedDB database is written in.
type IDBFormat struct {
	Layout  int  // user_version >> 4
	Version int  // the highest structured clone version in a value header (0: the older form)
	Unknown bool // some value has no header foxsync knows; it is left as it is
	broken  bool // the values cannot be read at all
}

// Newer: an older browser may not be able to read it, and foxsync cannot bring it to the older form. A single value
// that is not understood is no reason: the browser fails on that one value only.
func (f IDBFormat) Newer() bool {
	return f.Layout > idbLayoutNew || f.Version > cloneVersion
}

// cloneHeader reads the first 8 bytes of a value: a little-endian uint32 (scope in the low half, version in the high
// half) and the tag 0xFFF10000.
func cloneHeader(b []byte) (version int, ok bool) {
	if len(b) < 8 || binary.LittleEndian.Uint32(b[4:]) != 0xFFF10000 {
		return 0, false
	}
	return int(binary.LittleEndian.Uint16(b[2:])), true
}

func knownVersion(v int) bool { return v == 0 || v == cloneVersion }

// olderBlock returns the raw snappy block with the version bits of its header cleared. Where they are bytes of the first
// literal only those two bytes change, else the block is compressed again. Both give the same result for the same input.
func olderBlock(src, plain []byte) []byte {
	want := bytes.Clone(plain)
	want[2], want[3] = 0, 0
	_, i := binary.Uvarint(src)
	if i > 0 && i < len(src) && src[i]&3 == 0 {
		n, at := int(src[i]>>2), i+1
		if n >= 60 {
			at += n - 59
		}
		if at+4 <= len(src) {
			out := bytes.Clone(src)
			out[at+2], out[at+3] = 0, 0
			if got, err := snappy.Decode(nil, out); err == nil && bytes.Equal(got, want) {
				return out
			}
		}
	}
	return snappy.Encode(nil, want)
}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// maskedCRC is the checksum of a chunk. Firefox leaves out CRC32C's final inversion (mozilla); the format has it.
func maskedCRC(b []byte, mozilla bool) uint32 {
	c := crc32.Checksum(b, castagnoli)
	if mozilla {
		c = ^c
	}
	return (c>>15 | c<<17) + 0xa282ead8
}

// firstChunk reads a snappy framed stream up to its first data chunk. before holds the chunks ahead of it, mozilla says
// which checksum it carries.
func firstChunk(r io.Reader) (before, block, plain []byte, typ byte, mozilla bool, err error) {
	bad := errors.New("not a snappy framed value")
	for {
		var h [4]byte
		if _, err = io.ReadFull(r, h[:]); err != nil {
			return
		}
		n := int(h[1]) | int(h[2])<<8 | int(h[3])<<16
		if n > maxFramedChunk || len(before) > maxFramedChunk {
			return nil, nil, nil, 0, false, bad
		}
		body := make([]byte, n)
		if _, err = io.ReadFull(r, body); err != nil {
			return
		}
		if h[0] > 1 {
			before = append(append(before, h[:]...), body...)
			continue
		}
		if n < 4 {
			return nil, nil, nil, 0, false, bad
		}
		typ, block, plain = h[0], body[4:], body[4:]
		if typ == 0 {
			if l, lerr := snappy.DecodedLen(block); lerr != nil || l > maxFramedChunk {
				return nil, nil, nil, 0, false, bad
			}
			if plain, err = snappy.Decode(nil, block); err != nil {
				return
			}
		}
		have := binary.LittleEndian.Uint32(body)
		if mozilla = have == maskedCRC(plain, true); !mozilla && have != maskedCRC(plain, false) {
			err = bad
		}
		return
	}
}

// valueVersion is the structured clone version of a value stored in a file of its own.
func valueVersion(path string) (version int, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	_, _, plain, _, _, err := firstChunk(bufio.NewReader(f))
	if err != nil {
		return 0, false
	}
	return cloneHeader(plain)
}

// OlderValueFile rewrites a value file (snappy framed) of version 9 in the older form. Only its first chunk changes; the
// rest is copied as it is, however large.
func OlderValueFile(path string) (changed bool, err error) {
	if v, ok := valueVersion(path); !ok || v != cloneVersion {
		return false, nil
	}
	in, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer in.Close()
	r := bufio.NewReader(in)
	before, block, plain, typ, mozilla, err := firstChunk(r)
	if err != nil {
		return false, err
	}
	if typ == 0 {
		block = olderBlock(block, plain)
		if plain, err = snappy.Decode(nil, block); err != nil {
			return false, err
		}
	} else {
		block = bytes.Clone(block)
		block[2], block[3] = 0, 0
		plain = block
	}
	head := binary.LittleEndian.AppendUint32(before, uint32(typ)|uint32(len(block)+4)<<8)
	head = binary.LittleEndian.AppendUint32(head, maskedCRC(plain, mozilla))
	out, err := os.OpenFile(path+".older", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return false, err
	}
	defer os.Remove(path + ".older")
	_, err = out.Write(append(head, block...))
	if err == nil {
		_, err = io.Copy(out, r)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	in.Close()
	return true, fsutil.Rename(path+".older", path)
}

type idbRow struct {
	store int64
	key   any
}

// externalValue is the file id of a value too large for the database: data holds flags<<32 | index into file_ids, and
// the token there is "." and the id. Other tokens are blobs.
func externalValue(data int64, fileIDs string) (string, bool) {
	tokens := strings.Split(fileIDs, " ")
	i := int(uint32(data))
	if i < 0 || i >= len(tokens) {
		return "", false
	}
	id, ok := strings.CutPrefix(tokens[i], ".")
	return id, ok && isFileID(id)
}

// scanIDB reads the format of the database: the rows that name version 9 and the files of the large values.
func scanIDB(db *sql.DB, file func(id string) string) (f IDBFormat, rows []idbRow, files []string) {
	var uv int
	if db.QueryRow(`PRAGMA user_version`).Scan(&uv) != nil {
		return IDBFormat{Unknown: true, broken: true}, nil, nil
	}
	f.Layout = uv >> 4
	if f.Layout < idbLayoutOld || f.Layout > idbLayoutNew {
		return f, nil, nil
	}
	q, err := db.Query(`SELECT object_store_id, key, data, file_ids FROM object_data`)
	if err != nil {
		f.Unknown, f.broken = true, true
		return f, nil, nil
	}
	defer q.Close()
	var buf []byte // one for all values: only their first bytes are looked at
	for q.Next() {
		var row idbRow
		var data any
		var ids sql.NullString
		if q.Scan(&row.store, &row.key, &data, &ids) != nil {
			f.Unknown, f.broken = true, true
			break
		}
		version, ok := 0, false
		switch d := data.(type) {
		case []byte:
			if l, err := snappy.DecodedLen(d); err == nil && l < 1<<28 && l <= 22*len(d) { // more no packed value holds: 3 bytes stand for 64 at most
				if l > len(buf) {
					buf = make([]byte, l)
				}
				if plain, err := snappy.Decode(buf, d); err == nil {
					version, ok = cloneHeader(plain)
				}
			}
			if ok && version == cloneVersion {
				rows = append(rows, row)
			}
		case int64:
			id, isValue := externalValue(d, ids.String)
			if !isValue {
				break
			}
			path := ""
			if file != nil {
				path = file(id)
			}
			if path == "" {
				continue // not staged this time (too large, unreadable) or not asked for
			}
			if version, ok = valueVersion(path); ok {
				files = append(files, path)
			}
		}
		f.Version = max(f.Version, version)
		if !ok || !knownVersion(version) {
			f.Unknown = true
		}
	}
	if q.Err() != nil {
		f.Unknown, f.broken = true, true
	}
	return f, rows, files
}

// OlderIDB brings a copy of an add-on's IndexedDB database, never one a browser uses, to the older form: layout 26 and
// value headers without a version. file names the copy of the value file with that id ("" when there is none; nil leaves
// all files). Only version bits change, in every value that is understood. A database of a newer layout or value version
// is not touched at all, and a damaged one of layout 27 is an error: it can be neither read in full nor brought back.
func OlderIDB(path string, file func(id string) string) (changed bool, f IDBFormat, err error) {
	return olderIDB(path, file, func(string) {})
}

// olderIDB is OlderIDB; rewrote is told every value file that was written anew. A rewrite keeps the size, and file times
// are too coarse to show it.
func olderIDB(path string, file func(id string) string, rewrote func(path string)) (changed bool, f IDBFormat, err error) {
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(path, url.Values{}))
	if err != nil {
		return false, f, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	f, rows, files := scanIDB(db, file)
	if f.broken && f.Layout == idbLayoutNew {
		return false, f, errors.New("the database is damaged") // as it is, an older browser cannot open it at all
	}
	if f.broken || f.Newer() || f.Layout < idbLayoutOld {
		return false, f, nil
	}
	for _, p := range files {
		c, err := OlderValueFile(p)
		if err != nil {
			return changed, f, err
		}
		if c {
			rewrote(p)
		}
		changed = changed || c
	}
	if len(rows) == 0 && f.Layout == idbLayoutOld {
		return changed, f, nil
	}
	tx, err := db.Begin()
	if err != nil {
		return changed, f, err
	}
	defer tx.Rollback()
	for _, r := range rows {
		var data []byte
		if err := tx.QueryRow(`SELECT data FROM object_data WHERE object_store_id=? AND key=?`, r.store, r.key).Scan(&data); err != nil {
			return changed, f, err
		}
		plain, err := snappy.Decode(nil, data)
		if err != nil {
			return changed, f, err
		}
		if _, err := tx.Exec(`UPDATE object_data SET data=? WHERE object_store_id=? AND key=?`, olderBlock(data, plain), r.store, r.key); err != nil {
			return changed, f, err
		}
	}
	if _, err := tx.Exec("PRAGMA user_version=" + strconv.Itoa(idbLayoutOld<<4)); err != nil {
		return changed, f, err
	}
	if err := tx.Commit(); err != nil {
		return changed, f, err
	}
	if err := db.Close(); err != nil {
		return true, f, err
	}
	// the canonical form again, as staging writes it; the edited file is as good when the browser's schema cannot be copied
	_ = os.Remove(path + ".older")
	if places.Backup(path, path+".older") == nil {
		return true, f, fsutil.Rename(path+".older", path)
	}
	_ = os.Remove(path + ".older")
	return true, f, nil
}
