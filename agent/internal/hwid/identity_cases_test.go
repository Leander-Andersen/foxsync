package hwid

import "testing"

// Values that firmware and cheap network cards give to many computers. Each must be recognised as a filler: on Windows
// the mainboard and a network card with such values are already the two parts a block needs.
func TestKnownFillers(t *testing.T) {
	for _, c := range []Reading{
		{Kind: SystemUUID, Value: "00020003-0004-0005-0006-000700080009"}, // the known filler, printed without the byte swap (SMBIOS before 2.6)
		{Kind: SystemUUID, Value: "12345678-1234-5678-90AB-CDDEEFAABBCC"},
		{Kind: SystemUUID, Value: "00000000-0000-0000-0000-000000000001"},
		{Kind: NIC, Value: "88:88:88:88:87:88"},
		{Kind: NIC, Value: "00:11:22:33:44:55"},
		{Kind: NIC, Value: "00:00:00:00:00:01"},
		{Kind: Board, Value: "BSN12345678901234567"},
		{Kind: Board, Value: "MB-1234567890"},
		{Kind: Board, Value: "Type2 - Board Serial Number"},
		{Kind: Board, Value: "0x00000000"},
		{Kind: Board, Value: "Not Applicable"}, // control: known
	} {
		if _, v, why := normalise(c); why == "" {
			t.Errorf("%-12s %-40s is taken as an identity: %s", c.Kind, c.Value, v)
		}
	}
}

// The filler in raw firmware bytes: 00 02 00 03 00 04 00 05 00 06 00 07 00 08 00 09.
func TestFillerUUIDFromFirmwareBytes(t *testing.T) {
	raw := []byte{0, 2, 0, 3, 0, 4, 0, 5, 0, 6, 0, 7, 0, 8, 0, 9}
	for _, v := range [][2]byte{{3, 0}, {2, 8}, {2, 5}, {2, 4}} {
		u := smbiosUUID(raw, v[0], v[1])
		if _, why := normaliseUUID(u); why == "" {
			t.Errorf("SMBIOS %d.%d: %s is taken as an identity", v[0], v[1], u)
		}
	}
}

// One card with two or four ports counts once, also when its addresses pass xx:ff.
func TestPortsAcrossAByte(t *testing.T) {
	bad := 0
	for last := 0; last < 256; last++ {
		var rs []Reading
		for p := 0; p < 4; p++ {
			n := 0x4400 + last + p
			rs = append(rs, Reading{Kind: NIC, Where: "p", Value: hexMAC(n)})
		}
		_, s := Identity("salt", Computer{Readings: rs})
		if cards, _, _, _ := pieces(s); cards != 1 {
			bad++
		}
	}
	if bad > 0 {
		t.Errorf("%d of 256 four-port cards count as two network cards: such a card alone is a match", bad)
	}
}

func hexMAC(n int) string {
	const d = "0123456789abcdef"
	return "00:1b:21:3a:" + string([]byte{d[n>>12&15], d[n>>8&15], ':', d[n>>4&15], d[n&15]})
}

// Clouds whose virtual machines do not say qemu, kvm or vmware.
func TestVirtualMachinesOfClouds(t *testing.T) {
	for _, c := range [][2]string{
		{"Amazon EC2", "t3.medium"}, {"DigitalOcean", "Droplet"}, {"Hetzner", "vServer"}, {"OpenStack Foundation", "OpenStack Nova"},
		{"Alibaba Cloud", "Alibaba Cloud ECS"}, {"Apple Inc.", "Apple Virtualization Generic Platform"}, {"FreeBSD", "BHYVE"}, {"Nutanix", "AHV"},
		{"QEMU", "Standard PC"},
	} {
		if virtualBy(c[0], c[1]) == "" {
			t.Errorf("%s / %s counts as a real computer", c[0], c[1])
		}
	}
}

// What goes out must be accepted by the server: at most 48 values.
func TestNeverMoreThanTheServerTakes(t *testing.T) {
	var rs []Reading
	for card := 0; card < 6; card++ {
		for port := 0; port < 8; port++ {
			rs = append(rs, Reading{Kind: NIC, Where: "p", Value: "00:1b:21:3a:" + string("0123456789abcdef"[card]) + "0:0" + string("0123456789abcdef"[port])})
		}
	}
	rs = append(rs, Reading{Kind: Disk, Where: "sda", Value: "SERIAL12345"}, Reading{Kind: Board, Where: "f", Value: "BRD98765X"})
	if _, s := Identity("salt", Computer{Readings: rs}); len(s) > 48 {
		t.Errorf("%d values: the server refuses the whole report (invalid_hardware)", len(s))
	}
}

// The rules that refuse counted-up and near-empty values must leave ordinary ones alone, and Amazon's bare metal is a
// real computer.
func TestOrdinaryValuesStay(t *testing.T) {
	for _, c := range []Reading{
		{Kind: Board, Value: "PF2ABC12345"}, {Kind: Board, Value: "MB8812345Q7"}, {Kind: Disk, Value: "S4EWNX0M123456"},
		{Kind: Disk, Value: "WD-WX12345A8"}, {Kind: NIC, Value: "00:1b:21:3a:44:55"},
		{Kind: SystemUUID, Value: "4c4c4544-0042-3510-8051-b4c04f333132"},
	} {
		if _, _, why := normalise(c); why != "" {
			t.Errorf("%s %s: %s", c.Kind, c.Value, why)
		}
	}
	if virtualBy("Amazon EC2", "c5.metal") != "" {
		t.Error("bare metal counts as virtual")
	}
}
