package release

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mz(tag string) []byte { return append([]byte("MZ\x90\x00"), []byte(strings.Repeat(tag, 50))...) }

func TestManifestAcceptsTheWindowsFileOnly(t *testing.T) {
	for _, ok := range []string{"foxsync-linux-amd64", "foxsync-linux-armv7", "foxsync-windows-amd64.exe"} {
		if !fileRE.MatchString(ok) {
			t.Errorf("%s must be accepted", ok)
		}
	}
	for _, bad := range []string{"foxsync-windows-amd64", "foxsync-windows-arm64.exe", "foxsync-windows-amd64.exe.sh", "../foxsync-windows-amd64.exe", "foxsyncw.exe", "foxsync-windows-amd64.exex"} {
		if fileRE.MatchString(bad) {
			t.Errorf("%s must be refused", bad)
		}
	}
}

func TestMagicOK(t *testing.T) {
	if !magicOK(WindowsFile, mz("x")[:4]) || magicOK(WindowsFile, elf("x")[:4]) {
		t.Fatal("a .exe must start with MZ")
	}
	if !magicOK("foxsync-linux-amd64", elf("x")[:4]) || magicOK("foxsync-linux-amd64", mz("x")[:4]) {
		t.Fatal("a Linux file must start with ELF")
	}
}

// The whole update (signed manifest, floor, sha256, size, magic) runs for the Windows file name too; only the last
// step (how the new file takes the old one's place) differs, and that is tested below in both shapes.
func TestApplyWindowsFileOnLinux(t *testing.T) {
	u, f, exe, done := setup(t, func(f *fakeRelease) { f.binary = mz("new") }, "0.0.1")
	done()
	// a second server for the Windows name
	f.build(WindowsFile)
	srv := f.serve(WindowsFile)
	defer srv.Close()
	dir := filepath.Dir(exe)
	wexe := filepath.Join(dir, "foxsync.exe")
	if err := os.WriteFile(wexe, mz("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	u.Server, u.File, u.Exe = srv.URL, WindowsFile, wexe
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Apply(context.Background(), m, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(wexe); string(got) != string(mz("new")) {
		t.Fatal("not replaced")
	}
	// an ELF file under the .exe name is refused
	f.binary = elf("evil")
	f.build(WindowsFile)
	srv2 := f.serve(WindowsFile)
	defer srv2.Close()
	if err := os.WriteFile(wexe, mz("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	u.Server = srv2.URL
	m, err = u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Apply(context.Background(), m, false); err == nil || !strings.Contains(err.Error(), "not a Windows executable") {
		t.Fatalf("got %v", err)
	}
	if got, _ := os.ReadFile(wexe); string(got) != string(mz("old")) {
		t.Fatal("a refused download must leave the program alone")
	}
}

func TestUpdaterReplacesTheConsoleProgramWhenRunFromTheGUICopy(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "foxsync.exe"), mz("c"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "foxsyncw.exe"), mz("g"), 0o755); err != nil {
		t.Fatal(err)
	}
	u := &Updater{Exe: filepath.Join(d, "foxsyncw.exe")}
	got, err := u.exe()
	if err != nil || filepath.Base(got) != "foxsync.exe" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestSwapByRenameKeepsPrevAndPutsTheNewFileInPlace(t *testing.T) {
	d := t.TempDir()
	exe := filepath.Join(d, "foxsync.exe")
	tmp := filepath.Join(d, ".new")
	os.WriteFile(exe, mz("old"), 0o755)
	os.WriteFile(tmp, mz("new"), 0o755)
	os.WriteFile(exe+".prev", mz("older"), 0o755) // from an earlier update
	ran := false
	prev, err := swapByRename(tmp, exe, func() { ran = true })
	if err != nil || prev != exe+".prev" || !ran {
		t.Fatalf("%q %v %v", prev, err, ran)
	}
	if b, _ := os.ReadFile(exe); string(b) != string(mz("new")) {
		t.Fatal("new file not in place")
	}
	if b, _ := os.ReadFile(prev); string(b) != string(mz("old")) {
		t.Fatal("old file not kept")
	}
	if _, err := os.Stat(tmp); err == nil {
		t.Fatal("temp file left")
	}
}

func TestSwapByRenamePutsTheOldFileBackWhenTheSecondRenameFails(t *testing.T) {
	d := t.TempDir()
	exe := filepath.Join(d, "foxsync.exe")
	os.WriteFile(exe, mz("old"), 0o755)
	_, err := swapByRename(filepath.Join(d, "does-not-exist"), exe, func() {})
	if err == nil {
		t.Fatal("must fail")
	}
	if b, _ := os.ReadFile(exe); string(b) != string(mz("old")) {
		t.Fatal("the old program must be back in place")
	}
}

func TestRestoreByRename(t *testing.T) {
	d := t.TempDir()
	exe := filepath.Join(d, "foxsync.exe")
	os.WriteFile(exe, mz("new"), 0o755)
	os.WriteFile(exe+".prev", mz("old"), 0o755)
	if err := restoreByRename(exe+".prev", exe); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != string(mz("old")) {
		t.Fatal("not restored")
	}
	if _, err := os.Stat(exe + ".prev"); err == nil {
		t.Fatal(".prev must be consumed")
	}
}

func TestChangedSinceDetectsAReplacedProgramWithoutProc(t *testing.T) {
	d := t.TempDir()
	exe := filepath.Join(d, "foxsync.exe")
	os.WriteFile(exe, mz("one"), 0o755)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(exe, old, old)
	start, ok := snapOf(exe)
	if !ok {
		t.Fatal("snapshot")
	}
	now := time.Now()
	if changedSince(start, exe, now) {
		t.Fatal("unchanged file reported as replaced")
	}
	os.WriteFile(exe, mz("two-two"), 0o755) // replaced: different size, modified just now
	if changedSince(start, exe, now) {
		t.Fatal("a file modified within the settle time is still being written")
	}
	if !changedSince(start, exe, now.Add(2*settle)) {
		t.Fatal("replaced file not noticed")
	}
	os.WriteFile(exe, nil, 0o755)
	if changedSince(start, exe, now.Add(time.Hour)) {
		t.Fatal("an empty file does not count")
	}
	if changedSince(start, filepath.Join(d, "missing.exe"), now) {
		t.Fatal("a missing file does not count")
	}
}
