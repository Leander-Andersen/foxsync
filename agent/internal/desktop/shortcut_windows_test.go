package desktop

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

func TestWriteShortcut(t *testing.T) {
	dir := t.TempDir()
	lnk, target := filepath.Join(dir, "foxsync.lnk"), filepath.Join(dir, "foxsyncw.exe")
	if err := os.WriteFile(target, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second time replaces it
		if err := writeShortcut(lnk, target, "gui", dir); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(lnk)
	if err != nil {
		t.Fatal(err)
	}
	wide := &bytes.Buffer{}
	_ = binary.Write(wide, binary.LittleEndian, utf16.Encode([]rune("gui")))
	if !bytes.HasPrefix(b, []byte{0x4C, 0, 0, 0}) || !bytes.Contains(b, wide.Bytes()) {
		t.Fatalf("not a shortcut with the argument (%d bytes)", len(b))
	}
}
