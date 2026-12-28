package main

import (
	"bytes"
	"debug/pe"
	"encoding/xml"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// parsed is what a reader finds in VS_VERSIONINFO.
type parsed struct {
	strings map[string]string
	fixed   []byte
}

// parse reads the node at b[at:] and its children; every node, value and child must start on 4 bytes.
func parse(t *testing.T, b []byte, at int, path string, p *parsed) int {
	t.Helper()
	if at%4 != 0 {
		t.Fatalf("%s: node at %d is not aligned", path, at)
	}
	length, valueLen, typ := int(le.Uint16(b[at:])), int(le.Uint16(b[at+2:])), int(le.Uint16(b[at+4:]))
	var key []uint16
	i := at + 6
	for ; le.Uint16(b[i:]) != 0; i += 2 {
		key = append(key, le.Uint16(b[i:]))
	}
	path += "/" + string(utf16.Decode(key))
	i = (i + 2 + 3) &^ 3
	end := at + length
	switch {
	case valueLen > 0 && typ == 1: // the length of text is in UTF-16 units, the NUL included
		u := make([]uint16, valueLen-1)
		for k := range u {
			u[k] = le.Uint16(b[i+2*k:])
		}
		p.strings[path] = string(utf16.Decode(u))
		i += 2 * valueLen
	case valueLen > 0:
		if path == "/VS_VERSION_INFO" {
			p.fixed = b[i : i+valueLen]
		}
		i += valueLen
	}
	for i = (i + 3) &^ 3; i < end; i = (i + 3) &^ 3 {
		i = parse(t, b, i, path, p)
	}
	return end
}

func TestResource(t *testing.T) {
	for _, c := range []struct {
		version string
		numbers [4]uint16
	}{
		{"0.12.0-b.5", [4]uint16{0, 12, 0, 5}},
		{"0.12.0", [4]uint16{0, 12, 0, 65535}}, // above every b.N of it
		{"10.200.3000-b.40000", [4]uint16{10, 200, 3000, 40000}},
	} {
		n, err := numeric(c.version)
		if err != nil || n != c.numbers {
			t.Fatalf("%s: %v %v", c.version, n, err)
		}
		f, err := pe.NewFile(bytes.NewReader(object(resources(c.version, n))))
		if err != nil {
			t.Fatal(err)
		}
		s := f.Section(".rsrc")
		if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || s == nil || len(s.Relocs) != 4 {
			t.Fatal("not an amd64 object with four relocated resources")
		}
		data, err := s.Data()
		if err != nil {
			t.Fatal(err)
		}
		if got := resourceAt(data, int(s.Relocs[3].VirtualAddress), 24); string(got) != manifest {
			t.Fatalf("manifest: %q", got)
		}
		entry := int(s.Relocs[2].VirtualAddress)
		start, size := int(le.Uint32(data[entry:])), int(le.Uint32(data[entry+4:]))
		info := data[start : start+size]
		p := &parsed{strings: map[string]string{}}
		if got := parse(t, info, 0, "", p); got != len(info) {
			t.Fatalf("length %d of %d", got, len(info))
		}
		table := "/VS_VERSION_INFO/StringFileInfo/040904b0/"
		want := map[string]string{table + "FileDescription": "foxsync", table + "ProductName": "foxsync",
			table + "FileVersion": c.version, table + "ProductVersion": c.version, table + "LegalCopyright": copyright}
		if !maps.Equal(p.strings, want) {
			t.Fatalf("strings: %q", p.strings)
		}
		for _, at := range []int{8, 16} { // file version, product version
			got := [4]uint16{le.Uint16(p.fixed[at+2:]), le.Uint16(p.fixed[at:]), le.Uint16(p.fixed[at+6:]), le.Uint16(p.fixed[at+4:])}
			if got != c.numbers {
				t.Fatalf("numbers at %d: %v", at, got)
			}
		}
	}
}

func TestMalformedVersion(t *testing.T) {
	for _, v := range []string{"", "1", "1.2", "1.2.3.4", "v1.2.3", "1.2.x", "1.2.3-", "1.2.3 ", "1.2.3-b 1", "1.2.65536", "1.2.3-b.65536"} {
		if n, err := numeric(v); err == nil {
			t.Errorf("%q accepted as %v", v, n)
		}
	}
}

// resourceAt follows the directory of one type down to its data entry, which must be the relocated one.
func resourceAt(data []byte, entry int, kind uint32) []byte {
	types := int(le.Uint16(data[14:]))
	for i := range types {
		if le.Uint32(data[16+8*i:]) != kind {
			continue
		}
		at := int(le.Uint32(data[16+8*i+4:]) &^ 0x80000000) // the name directory
		at = int(le.Uint32(data[at+20:]) &^ 0x80000000)     // the language directory
		at = int(le.Uint32(data[at+20:]))
		if at != entry {
			return nil
		}
		start, size := int(le.Uint32(data[at:])), int(le.Uint32(data[at+4:]))
		return data[start : start+size]
	}
	return nil
}

func TestManifestAsksForNoRights(t *testing.T) {
	d := xml.NewDecoder(strings.NewReader(manifest))
	for {
		if _, err := d.Token(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(manifest, `level="asInvoker"`) || strings.Contains(manifest, "requireAdministrator") {
		t.Fatal("the programs run as the person who starts them")
	}
}

// Both programs show foxsync's icon and say whose they are.
func TestIconAndCopyright(t *testing.T) {
	list := resources("0.14.0-b.2", [4]uint16{0, 14, 0, 2})
	var kinds []uint32
	for _, r := range list {
		kinds = append(kinds, r.kind)
	}
	if !slices.Equal(kinds, []uint32{3, 14, 16, 24}) {
		t.Fatalf("resource types %v: icon, group, version, manifest, in this order", kinds)
	}
	png, group := list[0].data, list[1].data
	if !bytes.HasPrefix(png, []byte("\x89PNG")) || len(group) != 20 || group[6] != 0 || le.Uint32(group[14:]) != uint32(len(png)) || le.Uint16(group[18:]) != 1 {
		t.Fatalf("the icon group does not name the 256 pixel picture: %v", group)
	}
	p := &parsed{strings: map[string]string{}}
	parse(t, list[2].data, 0, "", p)
	if got := p.strings["/VS_VERSION_INFO/StringFileInfo/040904b0/LegalCopyright"]; !strings.Contains(got, "Copyright") {
		t.Fatalf("copyright %q", got)
	}
}
