package release

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mz(tag string) []byte { return append([]byte("MZ\x90\x00"), []byte(strings.Repeat(tag, 50))...) }

func TestManifestAcceptsTheTwoWindowsFilesOnly(t *testing.T) {
	for _, ok := range []string{"foxsync-linux-amd64", "foxsync-linux-armv7", "foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe"} {
		if !fileRE.MatchString(ok) {
			t.Errorf("%s must be accepted", ok)
		}
	}
	for _, bad := range []string{"foxsync-windows-amd64", "foxsync-windows-arm64.exe", "foxsync-windows-amd64.exe.sh", "../foxsync-windows-amd64.exe", "foxsyncw.exe", "foxsyncw-windows-amd64", "foxsyncw-windows-arm64.exe", "foxsync-windows-amd64.exex"} {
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

// serveWindows serves a signed manifest with both Windows files.
func serveWindows(t *testing.T, f *fakeRelease, console, gui []byte, badGUISum bool) string {
	t.Helper()
	sum := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
	guiSum := sum(gui)
	if badGUISum {
		guiSum = strings.Repeat("0", 64)
	}
	man, _ := json.Marshal(Manifest{Version: f.version, PublishedAt: "2026-12-09T00:00:00Z", Files: map[string]FileInfo{
		WindowsFile:    {SHA256: sum(console), Size: int64(len(console))},
		WindowsGUIFile: {SHA256: guiSum, Size: int64(len(gui))},
	}})
	sig := EncodeSignature(ed25519.Sign(f.priv, man))
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/agent/manifest.json":
			rw.Write(man)
		case "/agent/manifest.json.sig":
			rw.Write([]byte(sig))
		case "/agent/" + f.version + "/" + WindowsFile:
			rw.Write(console)
		case "/agent/" + f.version + "/" + WindowsGUIFile:
			rw.Write(gui)
		default:
			http.NotFound(rw, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func winSetup(t *testing.T) (*Updater, *fakeRelease, string) {
	u, f, exe, done := setup(t, nil, "0.0.1")
	done()
	dir := filepath.Dir(exe)
	wexe := filepath.Join(dir, "foxsync.exe")
	os.WriteFile(wexe, mz("old-console"), 0o755)
	os.WriteFile(filepath.Join(dir, "foxsyncw.exe"), mz("old-gui"), 0o755)
	u.File, u.Exe = WindowsFile, wexe
	return u, f, dir
}

func content(t *testing.T, path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The whole update (signed manifest, floor, sha256, size, magic) runs for the Windows file names too; the last step
// (how new files take the old ones' place) differs by OS and is tested below in both shapes.
func TestApplyWindowsPairOnLinux(t *testing.T) {
	u, f, dir := winSetup(t)
	u.Server = serveWindows(t, f, mz("new-console"), mz("new-gui"), false)
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Apply(context.Background(), m, false); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"foxsync.exe": "new-console", "foxsyncw.exe": "new-gui", "foxsync.exe.prev": "old-console", "foxsyncw.exe.prev": "old-gui"} {
		if content(t, filepath.Join(dir, name)) != string(mz(want)) {
			t.Errorf("%s is not %s", name, want)
		}
	}
	if _, err := u.Rollback(); err != nil { // both programs come back
		t.Fatal(err)
	}
	for name, want := range map[string]string{"foxsync.exe": "old-console", "foxsyncw.exe": "old-gui"} {
		if content(t, filepath.Join(dir, name)) != string(mz(want)) {
			t.Errorf("after rollback %s is not %s", name, want)
		}
	}
}

// A bad second file stops the update before either program is touched.
func TestApplyWindowsBadCompanionChangesNothing(t *testing.T) {
	u, f, dir := winSetup(t)
	u.Server = serveWindows(t, f, mz("new-console"), mz("new-gui"), true)
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Apply(context.Background(), m, false); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("got %v", err)
	}
	for name, want := range map[string]string{"foxsync.exe": "old-console", "foxsyncw.exe": "old-gui"} {
		if content(t, filepath.Join(dir, name)) != string(mz(want)) {
			t.Errorf("%s was changed by a failed update", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "foxsync.exe.prev")); err == nil {
		t.Error(".prev created by a failed update")
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".foxsync-update-") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}
}

func TestApplyWindowsRefusesELFUnderExeName(t *testing.T) {
	u, f, dir := winSetup(t)
	u.Server = serveWindows(t, f, elf("evil"), mz("new-gui"), false)
	m, _ := u.Fetch(context.Background())
	if _, err := u.Apply(context.Background(), m, false); err == nil || !strings.Contains(err.Error(), "not a Windows executable") {
		t.Fatalf("got %v", err)
	}
	if content(t, filepath.Join(dir, "foxsync.exe")) != string(mz("old-console")) {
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
