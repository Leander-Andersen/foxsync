package snapshot

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"foxsync/internal/policy"
)

// keepWriting dates the files as written just now, over and over, until the test ends.
func keepWriting(t *testing.T, paths ...string) {
	stop := make(chan struct{})
	var done sync.WaitGroup
	done.Add(1)
	go func() {
		defer done.Done()
		for {
			select {
			case <-stop:
				return
			default: // without a pause: a short sleep takes 15 ms on Windows
			}
			for _, p := range paths {
				now := time.Now()
				_ = os.Chtimes(p, now, now)
			}
		}
	}()
	t.Cleanup(func() { close(stop); done.Wait() })
}

func put(t *testing.T, dir, rel, text string) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAFileThatNeverStaysTheSameIsLeftOut(t *testing.T) {
	dir := t.TempDir()
	busy := put(t, dir, "chrome/a.css", "a{}")
	put(t, dir, "chrome/b.css", "b{}")
	keepWriting(t, busy)
	st, err := Stage(dir, t.TempDir(), policy.Embedded())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	if st.Files["chrome/a.css"] != nil || st.byRel["chrome/a.css"] != nil || st.Files["chrome/b.css"] == nil {
		t.Fatalf("staged %v", st.Files)
	}
	want := []DeferredFile{{Rel: "chrome/a.css", Target: policy.Common, Reason: "it is being written"}}
	if !slices.Equal(st.Deferred, want) {
		t.Fatalf("deferred %+v", st.Deferred)
	}
	var se srcError
	if _, err := copySteady(busy, filepath.Join(t.TempDir(), "x"), mustStat(t, busy)); !errors.As(err, &se) {
		t.Fatalf("copy: %v", err)
	}
}

func mustStat(t *testing.T, p string) os.FileInfo {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}

func TestSettingsThatNeverStayTheSameStopTheStaging(t *testing.T) {
	dir := t.TempDir()
	keepWriting(t, put(t, dir, "prefs.js", `user_pref("a", 1);`))
	st, err := Stage(dir, t.TempDir(), policy.Embedded())
	if err == nil {
		st.Cleanup()
		t.Fatal("settings that are being written were taken")
	}
	if !strings.Contains(err.Error(), "being written") {
		t.Fatal(err)
	}
}

// A file emptied a moment ago is about to be written: it waits, however long the writer takes. An old empty file is one.
func TestAJustEmptiedFileWaits(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "chrome/a.css", "")
	old := put(t, dir, "chrome/b.css", "")
	hour := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, hour, hour); err != nil {
		t.Fatal(err)
	}
	st, err := Stage(dir, t.TempDir(), policy.Embedded())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	if len(st.Deferred) != 1 || st.Deferred[0].Rel != "chrome/a.css" || st.Files["chrome/a.css"] != nil || st.Files["chrome/b.css"] == nil {
		t.Fatalf("deferred %+v, files %v", st.Deferred, st.Files)
	}
	put(t, dir, "prefs.js", "")
	if _, err := Stage(dir, t.TempDir(), policy.Embedded()); err == nil {
		t.Fatal("empty settings were taken: every setting would count as removed")
	}
}
