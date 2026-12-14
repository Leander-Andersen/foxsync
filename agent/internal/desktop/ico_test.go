package desktop

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestPNGToICO(t *testing.T) {
	p, err := iconFS.ReadFile("icons/tray-ok.png")
	if err != nil {
		t.Fatal(err)
	}
	ico := PNGToICO(p)
	if len(ico) != 22+len(p) {
		t.Fatalf("length %d", len(ico))
	}
	if !bytes.Equal(ico[:6], []byte{0, 0, 1, 0, 1, 0}) {
		t.Fatalf("header % x", ico[:6])
	}
	if size := binary.LittleEndian.Uint32(ico[14:]); int(size) != len(p) {
		t.Fatalf("image size field %d", size)
	}
	if off := binary.LittleEndian.Uint32(ico[18:]); off != 22 {
		t.Fatalf("offset field %d", off)
	}
	if !bytes.Equal(ico[22:], p) {
		t.Fatal("PNG data changed")
	}
	if got := PNGToICO([]byte("nope")); string(got) != "nope" {
		t.Fatal("non-PNG input must pass through")
	}
}

func TestTrayIconUnchangedOnLinux(t *testing.T) {
	linuxOnly(t)
	if b := TrayIcon("ok"); len(b) < 8 || string(b[1:4]) != "PNG" {
		t.Fatal("Linux tray icons must stay PNG")
	}
}
