package hwid

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func r(k Kind, where, value string) Reading { return Reading{Kind: k, Where: where, Value: value} }

// parts counts the parts of each kind of piece and how many values went out.
func pieces(s []Sent) (cards, disks, boards, values int) {
	seen := map[int]bool{}
	for _, v := range s {
		values++
		if seen[v.Part] {
			continue
		}
		seen[v.Part] = true
		switch v.Kind {
		case NIC:
			cards++
		case Disk, DiskID:
			disks++
		default:
			boards++
		}
	}
	return
}

func TestIdentityGroupsValuesOfOnePiece(t *testing.T) {
	_, s := Identity("salt", Computer{Readings: []Reading{
		r(SystemUUID, "firmware", "4c4c4544-0042-3510-8051-b4c04f4e3732"),
		r(Board, "firmware", "BRD123456X"),
		r(NIC, "eth0", "00:1b:21:33:44:55"),
		r(NIC, "eth1", "00:1b:21:33:44:56"), // the second port of the same card
		r(NIC, "wlan0", "a0:b1:c2:d3:e4:f5"),
		r(Disk, "nvme0n1", "S4EWNX0R123456"),
		r(DiskID, "nvme0n1", "0025385a11b2c3d4"),
		r(Disk, "nvme0n2", "S4EWNX0R123456"), // a second namespace of that disk
		r(Disk, "drive 1 (Model)", "WD-WX12A34567"),
		r(Disk, "drive 1 (Model) controller", "WDCONTROLLER1"),
	}})
	cards, disks, boards, values := pieces(s)
	if cards != 2 || disks != 2 || boards != 1 {
		t.Fatalf("cards %d, disks %d, boards %d: %v", cards, disks, boards, s)
	}
	if values != 9 {
		t.Fatalf("%d values", values)
	}
	for _, v := range s {
		if len(v.Hash) != 64 || v.Part < 0 || v.Part > 11 {
			t.Fatalf("%+v", v)
		}
	}
}

func TestIdentityLeavesOutWhatIdentifiesNothing(t *testing.T) {
	_, s := Identity("salt", Computer{Readings: []Reading{
		r(SystemUUID, "firmware", "03000200-0400-0500-0006-000700080009"),
		r(Board, "firmware", "To be filled by O.E.M."),
		{Kind: NIC, Where: "dock", Value: "00:11:22:33:44:55", LeftOut: "removable"},
		r(NIC, "vpn", "02:11:22:33:44:55"),
		{Kind: Disk, Where: "usb", Value: "USBDISK12345", LeftOut: "on USB"},
		r(Disk, "sda", "000000000000"),
		{Kind: Disk, Where: "sdb", Unread: "not there"},
	}})
	if len(s) != 0 {
		t.Fatalf("%v", s)
	}
	virtual, s := Identity("salt", Computer{Virtual: "container", Readings: []Reading{r(Disk, "sda", "HOSTDISK1234")}})
	if !virtual || len(s) != 0 {
		t.Fatalf("a container shows its host's disks and must send none: %v %v", virtual, s)
	}
}

func TestIdentityLimitAndOrder(t *testing.T) {
	var rs []Reading
	for i := 0; i < 20; i++ {
		rs = append(rs, r(NIC, "card", "00:1"+string(rune('0'+i%10))+":"+[]string{"11", "22"}[i/10]+":33:44:55"), r(Disk, "sd"+string(rune('a'+i)), "SERIALNR"+string(rune('A'+i))+"X"))
	}
	_, s := Identity("salt", Computer{Readings: rs})
	cards, disks, _, _ := pieces(s)
	if cards != 6 || disks != 6 {
		t.Fatalf("cards %d disks %d", cards, disks)
	}
	// the order in which the system lists things changes nothing
	for i, j := 0, len(rs)-1; i < j; i, j = i+1, j-1 {
		rs[i], rs[j] = rs[j], rs[i]
	}
	_, again := Identity("salt", Computer{Readings: rs})
	for i := range s {
		if s[i] != again[i] {
			t.Fatalf("differs at %d: %v %v", i, s[i], again[i])
		}
	}
}

// A released program must not be able to report made-up hardware.
func TestReleaseBuildsHaveNoMadeUpHardware(t *testing.T) {
	src, err := os.ReadFile("fake_testbuild.go")
	if err != nil || !strings.HasPrefix(string(src), "//go:build foxsynctest\n") {
		t.Fatalf("the made-up hardware must be behind the build tag: %v", err)
	}
	for _, f := range []string{"Makefile", "scripts/release.sh", "scripts/check-windows-build.sh"} {
		b, err := os.ReadFile(filepath.Join("..", "..", f))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "foxsynctest") || strings.Contains(string(b), "-tags") {
			t.Fatalf("%s builds with tags", f)
		}
	}
}
