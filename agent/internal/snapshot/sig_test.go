package snapshot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/policy"
)

// A file that was written again counts as changed although its size and its time are the old ones, and so does another
// file put in its place.
func TestFingerprintSeesHiddenChanges(t *testing.T) {
	needFileSig(t)
	dir := filepath.Join(t.TempDir(), strings.Repeat("a", 120), strings.Repeat("b", 120)) // longer than Windows' 260
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p, old := filepath.Join(dir, "a.db"), time.Now().Add(-time.Hour)
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(dir, name), old, old); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	sig := func() FileSig {
		t.Helper()
		s, ok := SigOfPath(p)
		if !ok || s.Size != 3 {
			t.Fatalf("no fingerprint: %+v", s)
		}
		return s
	}
	put("a.db", "one")
	first := sig()
	if sig() != first {
		t.Fatal("an untouched file has two fingerprints")
	}
	put("a.db", "two")
	second := sig()
	if second == first {
		t.Fatal("a rewritten file looks the same")
	}
	put("b.db", "two")
	if err := os.Rename(filepath.Join(dir, "b.db"), p); err != nil {
		t.Fatal(err)
	}
	if sig() == second {
		t.Fatal("a replaced file looks the same")
	}
}

// Where the time of an open file may come late, a database is not trusted while the browser runs; other files are.
func TestOpenDatabaseIsReadAgainWhereTimesComeLate(t *testing.T) {
	needFileSig(t)
	dir, idx, _ := indexProfile(t)
	if !IndexUnchanged(dir, policy.Embedded(), idx, false) {
		t.Fatal("set-up: a quiet profile is unchanged")
	}
	if IndexUnchanged(dir, policy.Embedded(), idx, true) == lateTimes {
		t.Error("open browser: the databases must be looked at exactly where times come late")
	}
	s, err := StageWith(dir, t.TempDir(), policy.Embedded(), StageOpts{Index: idx, Live: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Cleanup()
	for rel, f := range s.byRel {
		if policy.IsSQLiteName(rel) && f.Reused == lateTimes {
			t.Errorf("%s: reused %v", rel, f.Reused)
		}
	}
	if f := s.byRel["chrome/big.bin"]; f != nil && !f.Reused {
		t.Error("an ordinary file was read again")
	}
}
