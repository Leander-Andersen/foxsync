// Command gen writes the version resource of foxsync.exe and foxsyncw.exe, which `go build` links in from
// cmd/foxsync/rsrc_windows_amd64.syso. Its description is the name Windows shows for the program, for example above
// its notifications. The file belongs to one version: release.sh writes it before the Windows builds and deletes it
// afterwards. A build without it works, only without the description and version.
// Run in agent/: go run ./cmd/foxsync/gen [-o file] <version, e.g. 0.12.0-b.5>
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"os"
	"regexp"
	"strconv"
	"unicode/utf16"
)

// the versions release.sh accepts
var versionForm = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([0-9A-Za-z.]+))?$`)

var betaForm = regexp.MustCompile(`^b\.([0-9]+)$`)

// numeric is the four-number form: x.y.z-b.N is x.y.z.N, anything else x.y.z.0.
func numeric(version string) (n [4]uint16, err error) {
	m := versionForm.FindStringSubmatch(version)
	if m == nil {
		return n, fmt.Errorf("malformed version %q", version)
	}
	parts := []string{m[1], m[2], m[3], "0"}
	if b := betaForm.FindStringSubmatch(m[4]); b != nil {
		parts[3] = b[1]
	}
	for i, p := range parts {
		v, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return n, fmt.Errorf("version %q: %s is larger than 65535", version, p)
		}
		n[i] = uint16(v)
	}
	return n, nil
}

var le = binary.LittleEndian

func wide(s string) []byte {
	b := &bytes.Buffer{}
	_ = binary.Write(b, le, append(utf16.Encode([]rune(s)), 0))
	return b.Bytes()
}

func pad(b []byte) []byte { return append(b, make([]byte, -len(b)&3)...) }

// block is one node of VS_VERSIONINFO: length, value length, type (1 = text), key, value, children; 4-byte aligned.
func block(key string, value []byte, valueLen, typ int, children ...[]byte) []byte {
	b := pad(append(make([]byte, 6), wide(key)...))
	b = append(b, value...)
	for _, c := range children {
		b = append(pad(b), c...)
	}
	le.PutUint16(b, uint16(len(b)))
	le.PutUint16(b[2:], uint16(valueLen))
	le.PutUint16(b[4:], uint16(typ))
	return b
}

func str(key, value string) []byte {
	v := wide(value)
	return block(key, v, len(v)/2, 1)
}

func versionInfo(version string, n [4]uint16) []byte {
	hi, lo := uint32(n[0])<<16|uint32(n[1]), uint32(n[2])<<16|uint32(n[3])
	fixed := &bytes.Buffer{} // VS_FIXEDFILEINFO: signature, structure, file version, product version, ...
	_ = binary.Write(fixed, le, []uint32{0xFEEF04BD, 0x00010000, hi, lo, hi, lo, 0x3F, 0, 0x00040004, 1, 0, 0, 0})
	lang := &bytes.Buffer{}
	_ = binary.Write(lang, le, []uint16{0x0409, 1200}) // English (US), UTF-16
	return block("VS_VERSION_INFO", fixed.Bytes(), fixed.Len(), 0,
		block("StringFileInfo", nil, 0, 1,
			block("040904b0", nil, 0, 1, str("FileDescription", "foxsync"), str("FileVersion", version),
				str("ProductName", "foxsync"), str("ProductVersion", version))),
		block("VarFileInfo", nil, 0, 1, block("Translation", lang.Bytes(), lang.Len(), 0)))
}

// object wraps the version resource in a COFF object with one .rsrc section.
func object(data []byte) []byte {
	res := &bytes.Buffer{}
	put := func(v ...any) {
		for _, x := range v {
			_ = binary.Write(res, le, x)
		}
	}
	// three directory levels (type, name, language), each with one entry
	for level, id := range []uint32{16 /* RT_VERSION */, 1, 0x0409} {
		next := uint32(24 * (level + 1))
		if level < 2 {
			next |= 0x80000000 // another directory
		}
		put(uint32(0), uint32(0), uint32(0), uint16(0), uint16(1), id, next)
	}
	const entry, start = 72, 88
	put(uint32(start), uint32(len(data)), uint32(0), uint32(0)) // the address is relocated by the linker
	res.Write(data)
	section := pad(res.Bytes())

	const headers = 20 + 40
	reloc := headers + len(section)
	out := &bytes.Buffer{}
	w := func(v ...any) {
		for _, x := range v {
			_ = binary.Write(out, le, x)
		}
	}
	w(uint16(0x8664), uint16(1), uint32(0), uint32(reloc+10), uint32(1), uint16(0), uint16(0))
	w([8]byte{'.', 'r', 's', 'r', 'c'}, uint32(0), uint32(0), uint32(len(section)), uint32(headers), uint32(reloc), uint32(0),
		uint16(1), uint16(0), uint32(0x40000040)) // initialised data, readable
	out.Write(section)
	w(uint32(entry), uint32(0), uint16(3))                                                  // IMAGE_REL_AMD64_ADDR32NB
	w([8]byte{'.', 'r', 's', 'r', 'c'}, uint32(0), int16(1), uint16(0), uint8(3), uint8(0)) // the section's symbol
	w(uint32(4))                                                                            // empty string table
	return out.Bytes()
}

func main() {
	log.SetFlags(0)
	out := flag.String("o", "cmd/foxsync/rsrc_windows_amd64.syso", "file to write")
	flag.Parse()
	if flag.NArg() != 1 {
		log.Fatal("usage: go run ./cmd/foxsync/gen [-o file] <version>")
	}
	n, err := numeric(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, object(versionInfo(flag.Arg(0), n)), 0o644); err != nil {
		log.Fatal(err)
	}
}
