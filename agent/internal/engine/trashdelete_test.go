package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/state"
)

func trashEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home)
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	return &Engine{St: st, Cfg: &state.Config{}}, home
}

func addTrash(t *testing.T, e *Engine, entry string, meta trashMeta) string {
	t.Helper()
	p := filepath.Join(e.St.TrashDir(), entry)
	if err := os.MkdirAll(filepath.Join(p, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "sub", "f"), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeTrashMeta(p, meta); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPurgeTrashEntry(t *testing.T) {
	e, home := trashEngine(t)
	a := addTrash(t, e, "20260101-101010-firefox-a.one", trashMeta{Name: "one", Family: "firefox", Dir: "a.one"})
	b := addTrash(t, e, "20260102-101010-firefox-b.two", trashMeta{Name: "two", Family: "firefox", Dir: "b.two"})
	outside := filepath.Join(home, "precious")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(outside, "keep"), []byte("x"), 0o600)
	if err := os.Symlink(outside, filepath.Join(a, "link")); err != nil { // a link inside an entry must not be followed
		t.Fatal(err)
	}

	ts, err := e.ListTrash()
	if err != nil || len(ts) != 2 || ts[0].Size != 5 {
		t.Fatalf("list: %v %+v", err, ts)
	}
	got, n, err := e.PurgeTrashEntry("20260101-101010-firefox-a.one")
	if err != nil || got.Entry != "20260101-101010-firefox-a.one" || n < 5 {
		t.Fatalf("purge: %v %v %d", err, got, n)
	}
	for _, p := range []string{a, a + trashMetaSuffix} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("%s should be gone", p)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Fatal("followed a link out of the trash")
	}
	if _, err := os.Stat(b); err != nil {
		t.Fatal("removed the wrong entry")
	}
	if lb, _ := os.ReadFile(e.St.DaemonLogPath()); !strings.Contains(string(lb), "permanently deleted") {
		t.Fatalf("no audit line: %s", lb)
	}
	if _, _, err := e.PurgeTrashEntry("nothing-like-it"); err == nil {
		t.Fatal("unknown entry accepted")
	}
	done, _, err := e.PurgeAllTrash()
	if err != nil || len(done) != 1 {
		t.Fatalf("purge all: %v %v", err, done)
	}
	if ts, _ := e.ListTrash(); len(ts) != 0 {
		t.Fatalf("trash not empty: %v", ts)
	}
}

func TestRemoveTrashEntryRefusesEscapes(t *testing.T) {
	e, home := trashEngine(t)
	trash := e.St.TrashDir()
	outside := filepath.Join(home, "outside")
	_ = os.MkdirAll(outside, 0o700)
	_ = os.WriteFile(filepath.Join(outside, "keep"), []byte("x"), 0o600)
	_ = os.MkdirAll(trash, 0o700)
	for _, bad := range []string{"", ".", "..", "../outside", "a/b", `a\b`, "x" + trashMetaSuffix, "../../" + filepath.Base(home)} {
		if _, err := removeTrashEntry(trash, bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	// an entry that is a symlink to a folder outside
	if err := os.Symlink(outside, filepath.Join(trash, "linked")); err != nil {
		t.Fatal(err)
	}
	if _, err := removeTrashEntry(trash, "linked"); err == nil {
		t.Fatal("symlink entry accepted")
	}
	// a plain file
	_ = os.WriteFile(filepath.Join(trash, "file"), []byte("x"), 0o600)
	if _, err := removeTrashEntry(trash, "file"); err == nil {
		t.Fatal("file accepted")
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Fatal("outside folder was touched")
	}
	// the trash directory itself replaced by a link to somewhere else
	if err := os.RemoveAll(trash); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(home, "other")
	_ = os.MkdirAll(filepath.Join(other, "20260101-101010-firefox-x"), 0o700)
	if err := os.Symlink(other, trash); err != nil {
		t.Fatal(err)
	}
	if _, err := removeTrashEntry(trash, "20260101-101010-firefox-x"); err == nil {
		t.Fatal("linked trash directory accepted")
	}
	if _, err := os.Stat(filepath.Join(other, "20260101-101010-firefox-x")); err != nil {
		t.Fatal("folder behind the linked trash was removed")
	}
}

func TestRestoreTrashPicksFreeNameAndRegisters(t *testing.T) {
	e, home := trashEngine(t)
	root := filepath.Join(home, ".mozilla", "firefox")
	if err := os.MkdirAll(filepath.Join(root, "abc.work"), 0o700); err != nil { // the name is taken by another folder
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "profiles.ini"), []byte("[General]\nStartWithLastProfile=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "abc.work", "marker"), []byte("existing"), 0o600)
	entry := "20260101-101010-firefox-abc.work"
	tp := addTrash(t, e, entry, trashMeta{Name: "work", Family: "firefox", Root: root, Dir: "abc.work"})
	r, err := e.RestoreTrash(context.Background(), entry)
	if err != nil {
		t.Fatal(err)
	}
	if r.Path != filepath.Join(root, "abc.work-2") || r.Relinked {
		t.Fatalf("restored to %s (relinked %v)", r.Path, r.Relinked)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "abc.work", "marker")); string(b) != "existing" {
		t.Fatal("the existing folder was overwritten")
	}
	if _, err := os.Stat(filepath.Join(r.Path, "sub", "f")); err != nil {
		t.Fatal("content missing after restore")
	}
	for _, p := range []string{tp, tp + trashMetaSuffix} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("%s still in the trash", p)
		}
	}
	ini, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	if !strings.Contains(string(ini), "abc.work-2") {
		t.Fatalf("not registered in profiles.ini:\n%s", ini)
	}
}

func TestRestoreTrashBadFolderNameRefused(t *testing.T) {
	e, home := trashEngine(t)
	root := filepath.Join(home, ".mozilla", "firefox")
	_ = os.MkdirAll(root, 0o700)
	entry := "20260101-101010-firefox-abc.work"
	tp := addTrash(t, e, entry, trashMeta{Name: "work", Family: "firefox", Root: root, Dir: "../escape"})
	if _, err := e.RestoreTrash(context.Background(), entry); err == nil {
		t.Fatal("a folder name with a path was accepted")
	}
	if _, err := os.Stat(tp); err != nil {
		t.Fatal("the entry left the trash")
	}
}
