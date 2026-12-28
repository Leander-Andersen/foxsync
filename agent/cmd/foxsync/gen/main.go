// Command gen writes the version resource and the application manifest of foxsync.exe and foxsyncw.exe, which `go build` links in from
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

	"foxsync/internal/desktop"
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
	if m[4] == "" { // the release is above every b.N of it, so that a repair of an installer never puts one back
		parts[3] = "65535"
	}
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
				str("ProductName", "foxsync"), str("ProductVersion", version),
				str("LegalCopyright", copyright))),
		block("VarFileInfo", nil, 0, 1, block("Translation", lang.Bytes(), lang.Len(), 0)))
}

// copyright is what a program's properties show; NOTICE names the holder.
const copyright = "Copyright 2026 the foxsync author. PolyForm Noncommercial 1.0.0; see NOTICE."

// groupIcon is RT_GROUP_ICON for one picture, the RT_ICON number 1: a PNG, which Windows scales to the size it needs.
func groupIcon(png []byte) []byte {
	b := &bytes.Buffer{}
	// reserved, type icon, one picture; width and height (0 = 256), colours, reserved, planes, bits, size, its number
	for _, v := range []any{uint16(0), uint16(1), uint16(1), uint8(png[19]), uint8(png[23]), uint8(0), uint8(0), uint16(1), uint16(32), uint32(len(png)), uint16(1)} {
		_ = binary.Write(b, le, v)
	}
	return b.Bytes()
}

// manifest: no administrator rights (a program called "setup" is not to be guessed to need them), the common controls
// of today for the setup window, and sharp text on every screen.
const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
 <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3"><security><requestedPrivileges>
  <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
 </requestedPrivileges></security></trustInfo>
 <dependency><dependentAssembly>
  <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="amd64" publicKeyToken="6595b64144ccf1df" language="*"/>
 </dependentAssembly></dependency>
 <application xmlns="urn:schemas-microsoft-com:asm.v3"><windowsSettings>
  <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
  <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
  <longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
 </windowsSettings></application>
</assembly>
`

// resource is one entry of the .rsrc section: its type, its name (a number) and its bytes.
type resource struct {
	kind, id uint32
	data     []byte
}

// resources are what both programs carry, sorted by type as the format wants.
func resources(version string, n [4]uint16) []resource {
	icon := desktop.AppIconLarge()
	return []resource{
		{3, 1, icon},                     // RT_ICON
		{14, 1, groupIcon(icon)},         // RT_GROUP_ICON
		{16, 1, versionInfo(version, n)}, // RT_VERSION
		{24, 1, []byte(manifest)},        // RT_MANIFEST
	}
}

// object wraps the resources in a COFF object with one .rsrc section.
func object(list []resource) []byte {
	res := &bytes.Buffer{}
	put := func(v ...any) {
		for _, x := range v {
			_ = binary.Write(res, le, x)
		}
	}
	// a directory of the types, then for each type one of its name and one of its language, then the data entries
	const dir, entry, data = 16, 8, 16
	n := len(list)
	names := dir + n*entry           // where the name directories start
	langs := names + n*(dir+entry)   // the language directories
	entries := langs + n*(dir+entry) // the data entries
	start := entries + n*data        // the bytes
	header := func(count int) { put(uint32(0), uint32(0), uint32(0), uint16(0), uint16(count)) }
	header(n)
	for i, r := range list {
		put(r.kind, uint32(0x80000000|(names+i*(dir+entry))))
	}
	for i, r := range list {
		header(1)
		put(r.id, uint32(0x80000000|(langs+i*(dir+entry))))
	}
	for i := range list {
		header(1)
		put(uint32(0x0409), uint32(entries+i*data))
	}
	at := start
	for _, r := range list {
		put(uint32(at), uint32(len(r.data)), uint32(0), uint32(0)) // the address is relocated by the linker
		at += len(pad(r.data))
	}
	for _, r := range list {
		res.Write(pad(append([]byte(nil), r.data...)))
	}
	section := pad(res.Bytes())

	const headers = 20 + 40
	reloc := headers + len(section)
	symbols := reloc + 10*n
	out := &bytes.Buffer{}
	w := func(v ...any) {
		for _, x := range v {
			_ = binary.Write(out, le, x)
		}
	}
	w(uint16(0x8664), uint16(1), uint32(0), uint32(symbols), uint32(1), uint16(0), uint16(0))
	w([8]byte{'.', 'r', 's', 'r', 'c'}, uint32(0), uint32(0), uint32(len(section)), uint32(headers), uint32(reloc), uint32(0),
		uint16(n), uint16(0), uint32(0x40000040)) // initialised data, readable
	out.Write(section)
	for i := range list {
		w(uint32(entries+i*data), uint32(0), uint16(3)) // IMAGE_REL_AMD64_ADDR32NB
	}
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
	if err := os.WriteFile(*out, object(resources(flag.Arg(0), n)), 0o644); err != nil {
		log.Fatal(err)
	}
}
