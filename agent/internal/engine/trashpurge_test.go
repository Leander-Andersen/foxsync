package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPurgeTrash(t *testing.T) {
	root := t.TempDir()
	trash := filepath.Join(root, "trash")
	outside := filepath.Join(root, "outside") // must survive: reached only through links
	for _, d := range []string{trash, outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "precious"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)
	stamp := func(age time.Duration) string { return now.Add(-age).Format("20060102-150405") }
	day := 24 * time.Hour
	old := stamp(40*day) + "-firefox-abc.default"
	young := stamp(5*day) + "-firefox-def.work"
	edge := stamp(30*day+time.Hour) + "-waterfox-ghi.old"
	for _, e := range []string{old, young, edge} {
		if err := os.MkdirAll(filepath.Join(trash, e, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(trash, e, "sub", "f"), []byte("x"), 0o600)
		_ = os.WriteFile(filepath.Join(trash, e+trashMetaSuffix), []byte("{}"), 0o600)
	}
	// a link inside an old entry that points outside the trash: RemoveAll must not follow it
	if err := os.Symlink(outside, filepath.Join(trash, old, "link")); err != nil {
		t.Fatal(err)
	}
	// an old-looking symlink entry in the trash: left alone, not followed
	linkEntry := stamp(90*day) + "-firefox-linked"
	if err := os.Symlink(outside, filepath.Join(trash, linkEntry)); err != nil {
		t.Fatal(err)
	}
	// no valid stamp: never touched however old it may be
	odd := "notes-from-me"
	if err := os.MkdirAll(filepath.Join(trash, odd), 0o700); err != nil {
		t.Fatal(err)
	}
	// a plain file that looks like an entry
	if err := os.WriteFile(filepath.Join(trash, stamp(90*day)+"-firefox-file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got, err := PurgeTrash(trash, 0, now); err != nil || len(got) != 0 {
		t.Fatalf("off must remove nothing: %v %v", got, err)
	}
	got, err := PurgeTrash(trash, 30*day, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("removed %v, want the two entries older than 30 days", got)
	}
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	for _, e := range []string{old, edge} {
		if exists(filepath.Join(trash, e)) || exists(filepath.Join(trash, e+trashMetaSuffix)) {
			t.Errorf("%s (or its sidecar) is still there", e)
		}
	}
	for _, e := range []string{young, young + trashMetaSuffix, linkEntry, odd, stamp(90*day) + "-firefox-file"} {
		if !exists(filepath.Join(trash, e)) {
			t.Errorf("%s was removed but must stay", e)
		}
	}
	if !exists(filepath.Join(outside, "precious")) {
		t.Fatal("a link was followed out of the trash")
	}

	// the trash directory itself being a link: nothing happens
	link := filepath.Join(root, "trashlink")
	if err := os.Symlink(trash, link); err != nil {
		t.Fatal(err)
	}
	if got, _ := PurgeTrash(link, time.Nanosecond, now); len(got) != 0 {
		t.Fatalf("followed the trash link: %v", got)
	}
	if got, err := PurgeTrash(filepath.Join(root, "missing"), day, now); err != nil || len(got) != 0 {
		t.Fatalf("missing trash: %v %v", got, err)
	}
}
