// Command gen writes rsrc_windows_amd64.syso, which `go build` links into foxsync.exe and foxsyncw.exe: the version
// resource whose description is the name Windows shows for the program, for example above its notifications.
// Run: go generate ./cmd/foxsync
package main

import (
	"bytes"
	"encoding/binary"
	"log"
	"os"
	"unicode/utf16"
)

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

func versionInfo() []byte {
	fixed := &bytes.Buffer{} // VS_FIXEDFILEINFO; the version numbers stay 0, `foxsync version` says which it is
	_ = binary.Write(fixed, le, []uint32{0xFEEF04BD, 0x00010000, 0, 0, 0, 0, 0x3F, 0, 0x00040004, 1, 0, 0, 0})
	lang := &bytes.Buffer{}
	_ = binary.Write(lang, le, []uint16{0x0409, 1200}) // English (US), UTF-16
	return block("VS_VERSION_INFO", fixed.Bytes(), fixed.Len(), 0,
		block("StringFileInfo", nil, 0, 1,
			block("040904b0", nil, 0, 1, str("FileDescription", "foxsync"), str("ProductName", "foxsync"))),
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
	if err := os.WriteFile("rsrc_windows_amd64.syso", object(versionInfo()), 0o644); err != nil {
		log.Fatal(err)
	}
}
