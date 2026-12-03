package discover

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestUnregisterProfileKeepsTheRestByteForByte(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"a.one", "b.two", "c.three"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ini := "# keep this comment\r\n[Profile0]\r\nName=one\r\nIsRelative=1\r\nPath=a.one\r\n\r\n[Install4F96]\r\nDefault=a.one\r\n\r\n[Profile1]\r\nName=two\r\nIsRelative=1\r\nPath=b.two\r\nUnknown=keep\r\n\r\n[Profile2]\r\nName=three\r\nIsRelative=1\r\nPath=c.three\r\n\r\n[General]\r\nStartWithLastProfile=1\r\n"
	file := filepath.Join(root, "profiles.ini")
	if err := os.WriteFile(file, []byte(ini), 0o644); err != nil {
		t.Fatal(err)
	}
	bak, err := UnregisterProfile(root, filepath.Join(root, "b.two"), "t1")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(file)
	// the later [Profile2] is renumbered to [Profile1]: Firefox stops reading at the first missing index
	want := strings.Replace(ini, "[Profile1]\r\nName=two\r\nIsRelative=1\r\nPath=b.two\r\nUnknown=keep\r\n\r\n", "", 1)
	want = strings.Replace(want, "[Profile2]", "[Profile1]", 1)
	if string(got) != want {
		t.Fatalf("ini changed more than the one section:\n%q\nwant\n%q", got, want)
	}
	if b, _ := os.ReadFile(bak); string(b) != ini {
		t.Fatalf("backup differs")
	}
	if _, err := UnregisterProfile(root, filepath.Join(root, "b.two"), "t2"); err == nil {
		t.Fatal("a profile that is not listed must be an error")
	}
	// a running browser in the root blocks it
	if err := os.Symlink("127.0.0.1:+"+strconv.Itoa(os.Getpid()), filepath.Join(root, "c.three", "lock")); err != nil {
		t.Fatal(err)
	}
	if _, err := UnregisterProfile(root, filepath.Join(root, "a.one"), "t3"); err == nil {
		t.Fatal("must refuse while a profile of the root is in use")
	}
}
