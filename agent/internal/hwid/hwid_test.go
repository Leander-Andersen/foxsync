package hwid

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

// rawSMBIOS makes a RawSMBIOSData block with a system and a baseboard structure.
func rawSMBIOS(major, minor byte, vendor, product string, uuid []byte, boardSerial string) []byte {
	structure := func(kind byte, area []byte, strs ...string) []byte {
		b := append([]byte{kind, byte(4 + len(area)), 0, 0}, area...)
		for _, s := range strs {
			b = append(append(b, s...), 0)
		}
		if len(strs) == 0 {
			b = append(b, 0)
		}
		return append(b, 0)
	}
	system := append([]byte{1, 2, 0, 0}, uuid...)
	system = append(system, 6, 0, 0) // wake-up type, SKU, family
	table := structure(0, make([]byte, 20))
	table = append(table, structure(1, system, vendor, product)...)
	table = append(table, structure(2, []byte{1, 2, 0, 3}, "Maker", "Board", boardSerial)...)
	table = append(table, structure(127, nil)...)
	head := []byte{0, major, minor, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(head[4:], uint32(len(table)))
	return append(head, table...)
}

// the made-up computer: its UUID as the firmware stores it (SMBIOS 3.x)
var firmwareUUID = []byte{0x78, 0x56, 0x34, 0x12, 0x34, 0x12, 0x78, 0x56, 0x9a, 0xbc, 0xde, 0xf0, 0x11, 0x22, 0x33, 0x44}

func descriptor(bus uint32, removable bool, model, serial string) []byte {
	b := make([]byte, 40)
	if removable {
		b[10] = 1
	}
	put := func(at int, s string) {
		if s != "" {
			binary.LittleEndian.PutUint32(b[at:], uint32(len(b)))
			b = append(append(b, s...), 0)
		}
	}
	put(16, model)
	put(24, serial)
	binary.LittleEndian.PutUint32(b[28:], bus)
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)))
	return b
}

func identifyAnswer(serial string) []byte {
	b := nvmeIdentifyQuery()
	id := b[8+protocolSpecificDataLength:]
	copy(id[4:24], fmt.Sprintf("%-20s", serial))
	return b
}

func ids(readings []Reading) map[string]bool {
	m := map[string]bool{}
	for _, p := range Build("salt", readings) {
		if p.State == OK {
			m[string(p.Kind)+" "+p.Hash] = true
		}
	}
	return m
}

// The same made-up computer read the Windows way and the Linux way gives the same hashes.
func TestBothSystemsGiveTheSameHashes(t *testing.T) {
	s, err := parseRawSMBIOS(rawSMBIOS(3, 2, "Maker", "Model", firmwareUUID, "  bs-4711 XYZ "))
	if err != nil {
		t.Fatal(err)
	}
	sata, err := parseStorageDeviceDescriptor(descriptor(busSata, false, "Disk A", "     S4EVNF0M123456X"))
	if err != nil {
		t.Fatal(err)
	}
	// the old hex form of an ATA serial: every pair swapped
	swapped := []byte("DWW-XC1234567890    ")
	for i := 0; i < len(swapped); i += 2 {
		swapped[i], swapped[i+1] = swapped[i+1], swapped[i]
	}
	old := hex.EncodeToString(swapped)
	nvme, err := parseStorageDeviceDescriptor(descriptor(busNvme, false, "Disk N", "0025_3851_2345_6789."))
	if err != nil {
		t.Fatal(err)
	}
	controller, err := parseNvmeIdentify(identifyAnswer("S649NL0T123456"))
	if err != nil {
		t.Fatal(err)
	}
	win := []Reading{
		{Kind: SystemUUID, Value: s.UUID},
		{Kind: Board, Value: s.BoardSerial},
		{Kind: NIC, Value: "F4A475010203"},
		{Kind: Disk, Value: sata.Serial, ATA: true},
		{Kind: Disk, Value: old, ATA: true},
		{Kind: Disk, Value: nvme.Serial},
		{Kind: Disk, Value: controller},
	}
	vpd := append([]byte{0, 0x80, 0, 20}, "     S4EVNF0M123456X"...)
	linuxSATA, err := parseVPD80(vpd)
	if err != nil {
		t.Fatal(err)
	}
	lin := []Reading{
		{Kind: SystemUUID, Value: "12345678-1234-5678-9abc-def011223344\n"},
		{Kind: Board, Value: "BS-4711 XYZ"},
		{Kind: NIC, Value: "f4:a4:75:01:02:03"},
		{Kind: Disk, Value: linuxSATA, ATA: false},
		{Kind: Disk, Value: "DWW-XC1234567890"},
		{Kind: DiskID, Value: "00 25 38 51 23 45 67 89"},
		{Kind: Disk, Value: "S649NL0T123456      "},
	}
	a, b := ids(win), ids(lin)
	if len(a) != len(win) || len(b) != len(lin) {
		t.Fatalf("usable: windows %d, linux %d, want %d", len(a), len(b), len(win))
	}
	for k := range a {
		if !b[k] {
			t.Errorf("Windows has %s, Linux does not", k)
		}
	}
}

func TestSMBIOSByteOrderByVersion(t *testing.T) {
	for _, c := range []struct {
		major, minor byte
		want         string
	}{
		{2, 5, "78563412-3412-7856-9abc-def011223344"},
		{2, 6, "12345678-1234-5678-9abc-def011223344"},
		{3, 0, "12345678-1234-5678-9abc-def011223344"},
	} {
		s, err := parseRawSMBIOS(rawSMBIOS(c.major, c.minor, "Maker", "Model", firmwareUUID, "x"))
		if err != nil || s.UUID != c.want || s.Vendor != "Maker" || s.Product != "Model" {
			t.Errorf("%d.%d: %q %v", c.major, c.minor, s.UUID, err)
		}
	}
}

func TestFillersAreRejected(t *testing.T) {
	for _, r := range []Reading{
		{Kind: Board, Value: "To Be Filled By O.E.M."},
		{Kind: Board, Value: "Default string"},
		{Kind: Board, Value: ""},
		{Kind: Board, Value: "   "},
		{Kind: Board, Value: "0000000000"},
		{Kind: Board, Value: "........"},
		{Kind: Board, Value: "123456789"},
		{Kind: Board, Value: "ab1"},
		{Kind: Board, Value: "abc\x01defgh"},
		{Kind: Disk, Value: "XXXXXXXXXXXX"},
		{Kind: Disk, Value: strings.Repeat("20", 20), ATA: true},
		{Kind: Disk, Value: "0000_0000_0000_0000."},
		{Kind: DiskID, Value: "eui.0000000000000000"},
		{Kind: DiskID, Value: "00112233"},
		{Kind: SystemUUID, Value: "00000000-0000-0000-0000-000000000000"},
		{Kind: SystemUUID, Value: "FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF"},
		{Kind: SystemUUID, Value: "03000200-0400-0500-0006-000700080009"},
		{Kind: SystemUUID, Value: "not a uuid"},
		{Kind: NIC, Value: "00:00:00:00:00:00"},
		{Kind: NIC, Value: "ff:ff:ff:ff:ff:ff"},
		{Kind: NIC, Value: "01:00:5e:00:00:01"},
		{Kind: NIC, Value: "02:42:ac:11:00:02"},
		{Kind: NIC, Value: "00:11:22"},
	} {
		p := Build("salt", []Reading{r})[0]
		if p.State != Filler || p.Hash != "" || p.Why == "" {
			t.Errorf("%s %q: %s %q", r.Kind, r.Value, p.State, p.Why)
		}
	}
}

func TestNoRawValueIsPrinted(t *testing.T) {
	secrets := []string{"SN4711ABCDEF", "f4:a4:75:0a:0b:0c", "12345678-1234-5678-9abc-def011223344", "USBSERIAL99"}
	c := Computer{Readings: []Reading{
		{Kind: Disk, Where: "sda", Value: secrets[0]},
		{Kind: NIC, Where: "eth0", Value: secrets[1]},
		{Kind: SystemUUID, Where: "firmware", Value: secrets[2]},
		{Kind: Disk, Where: "sdb", Value: secrets[3], LeftOut: "on USB"},
	}}
	var out bytes.Buffer
	Print(&out, c)
	text := strings.ToLower(out.String() + fmt.Sprintf("%+v", Build(TrialSalt, c.Readings)))
	for _, s := range append(secrets, "f4a4750a0b0c", "f4-a4-75", "def011223344") {
		if strings.Contains(text, strings.ToLower(s)) {
			t.Errorf("%q is in the output:\n%s", s, out.String())
		}
	}
	for _, want := range []string{"Usable values: 3", "not used: on USB", Build(TrialSalt, c.Readings)[0].Short()} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
}

func TestHashSeparatesKindAndSalt(t *testing.T) {
	a := Hash("s", Disk, "ABCDEF")
	if len(a) != 64 || a == Hash("s", Board, "ABCDEF") || a == Hash("t", Disk, "ABCDEF") {
		t.Fatal("kind and salt must be part of the hash")
	}
}

func TestVirtualMachines(t *testing.T) {
	for _, c := range [][2]string{{"QEMU", "Standard PC"}, {"VMware, Inc.", "x"}, {"innotek GmbH", "VirtualBox"}, {"Microsoft Corporation", "Virtual Machine"}} {
		if virtualBy(c[0], c[1]) == "" {
			t.Errorf("%v not recognised", c)
		}
	}
	for _, c := range [][2]string{{"Microsoft Corporation", "Surface Laptop"}, {"Maker", "Model"}} {
		if virtualBy(c[0], c[1]) != "" {
			t.Errorf("%v taken for a virtual machine", c)
		}
	}
}

// Cut off, wrong lengths, hostile sizes: an error or less data, never a panic.
func TestDamagedAnswers(t *testing.T) {
	good := [][]byte{
		rawSMBIOS(3, 2, "Maker", "Model", firmwareUUID, "BS-4711"),
		descriptor(busSata, false, "Disk A", "S4EVNF0M123456X"),
		identifyAnswer("S649NL0T123456"),
		append([]byte{0, 0x80, 0, 6}, "ABCDEF"...),
	}
	for _, b := range good {
		for n := 0; n <= len(b); n++ {
			parseEverything(b[:n])
		}
		for at := 0; at < len(b) && at < 200; at++ {
			for _, v := range []byte{0, 1, 3, 4, 0x7f, 0xff} {
				m := append([]byte(nil), b...)
				m[at] = v
				parseEverything(m)
			}
		}
	}
	huge := rawSMBIOS(3, 2, "Maker", "Model", firmwareUUID, "BS-4711")
	binary.LittleEndian.PutUint32(huge[4:], 0xffffffff)
	if _, err := parseRawSMBIOS(huge); err == nil {
		t.Error("a table longer than the answer was accepted")
	}
	q := identifyAnswer("S649NL0T123456")
	binary.LittleEndian.PutUint32(q[24:], 0xfffffff0) // ProtocolDataOffset
	if _, err := parseNvmeIdentify(q); err == nil {
		t.Error("an offset outside the answer was accepted")
	}
	d := descriptor(busSata, false, "Disk A", "S4EVNF0M123456X")
	binary.LittleEndian.PutUint32(d[24:], 0xfffffff0)
	if got, err := parseStorageDeviceDescriptor(d); err != nil || got.Serial != "" {
		t.Error("a serial outside the answer", got.Serial, err)
	}
	if _, err := parseVPD80([]byte{0, 0x80, 0xff, 0xff, 'a'}); err == nil {
		t.Error("a VPD page longer than the file was accepted")
	}
}

func parseEverything(b []byte) {
	parseRawSMBIOS(b)
	parseSMBIOSTable(b, 3, 0)
	parseStorageDeviceDescriptor(b)
	parseNvmeIdentify(b)
	parseVPD80(b)
}

func FuzzParsers(f *testing.F) {
	f.Add(rawSMBIOS(3, 2, "Maker", "Model", firmwareUUID, "BS-4711"))
	f.Add(descriptor(busNvme, false, "Disk N", "0025_3851_2345_6789."))
	f.Add(identifyAnswer("S649NL0T123456")[:80])
	f.Add([]byte{0, 0x80, 0, 6, 'A', 'B', 'C', 'D', 'E', 'F'})
	f.Fuzz(func(t *testing.T, b []byte) {
		parseEverything(b)
		for _, k := range []Kind{NIC, Disk, DiskID, Board, SystemUUID} {
			Build("s", []Reading{{Kind: k, Value: string(b), ATA: true}})
		}
	})
}
