package platform

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakePE is the smallest image PatchSubsystemGUI accepts: MZ, a PE header at 0x80, a PE32+ optional header.
func fakePE(subsystem uint16, payload string) []byte {
	b := make([]byte, 0x80+24+240)
	b[0], b[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(b[0x3C:], 0x80)
	copy(b[0x80:], "PE\x00\x00")
	binary.LittleEndian.PutUint16(b[0x80+24:], 0x20b)
	binary.LittleEndian.PutUint16(b[0x80+24+68:], subsystem)
	return append(b, payload...)
}

func TestPatchSubsystemGUI(t *testing.T) {
	in := fakePE(3, "code")
	out, err := PatchSubsystemGUI(in)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(out[0x80+24+68:]) != 2 {
		t.Fatal("subsystem not changed to GUI")
	}
	if binary.LittleEndian.Uint16(in[0x80+24+68:]) != 3 {
		t.Fatal("input must not be modified")
	}
	if len(out) != len(in) || !bytes.Equal(out[:0x80+24+68], in[:0x80+24+68]) || !bytes.Equal(out[0x80+24+70:], in[0x80+24+70:]) {
		t.Fatal("only the two subsystem bytes may change")
	}
	for _, bad := range [][]byte{nil, []byte("ELF not a pe at all, but long enough to pass the length check..............."), fakePE(9, "x")} {
		if _, err := PatchSubsystemGUI(bad); err == nil {
			t.Fatal("must refuse")
		}
	}
	trunc := fakePE(3, "")[:0x80+30]
	if _, err := PatchSubsystemGUI(trunc); err == nil {
		t.Fatal("truncated header must be refused")
	}
}

func TestConsoleExeForAndGUICopyPath(t *testing.T) {
	d := filepath.Join(string(filepath.Separator), "x", "foxsync")
	if got := ConsoleExeFor(filepath.Join(d, "foxsyncw.exe")); got != filepath.Join(d, "foxsync.exe") {
		t.Fatal(got)
	}
	if got := ConsoleExeFor(filepath.Join(d, "FOXSYNCW.EXE")); got != filepath.Join(d, "foxsync.exe") {
		t.Fatal(got)
	}
	if got := ConsoleExeFor("/usr/bin/foxsync"); got != "/usr/bin/foxsync" {
		t.Fatal("other names must pass through")
	}
	if GUICopyPath(filepath.Join(d, "foxsync.exe")) != filepath.Join(d, "foxsyncw.exe") {
		t.Fatal("copy path")
	}
}

func TestEnsureGUICopyRefreshesWhenTheConsoleProgramChanges(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "foxsync.exe")
	if err := os.WriteFile(exe, fakePE(3, "v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	g, err := EnsureGUICopy(exe)
	if err != nil || g != filepath.Join(dir, GUIName) {
		t.Fatalf("%q %v", g, err)
	}
	b, _ := os.ReadFile(g)
	if binary.LittleEndian.Uint16(b[0x80+24+68:]) != 2 || !bytes.HasSuffix(b, []byte("v1")) {
		t.Fatal("copy is not a GUI build of v1")
	}
	fi1, _ := os.Stat(g)
	if g2, err := EnsureGUICopy(g); err != nil || g2 != g { // called with the GUI path itself
		t.Fatalf("%q %v", g2, err)
	}
	if fi2, _ := os.Stat(g); !fi2.ModTime().Equal(fi1.ModTime()) {
		t.Fatal("an up-to-date copy must not be rewritten")
	}
	// the console program is replaced (an update): same size, newer
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(exe, fakePE(3, "v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureGUICopy(exe); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(g)
	if !bytes.HasSuffix(b, []byte("v2")) {
		t.Fatal("copy was not refreshed")
	}
	if old, _ := filepath.Glob(g + ".old-*"); len(old) != 1 {
		t.Fatalf("the replaced copy is moved aside, got %v", old)
	}
}

func TestBackgroundExeIsUnchangedOffWindows(t *testing.T) {
	if os.PathSeparator == '/' && BackgroundExe("/x/foxsync") != "/x/foxsync" {
		t.Fatal("Linux must keep using the binary itself")
	}
}
