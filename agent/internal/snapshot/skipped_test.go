package snapshot

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"

	sqlite "modernc.org/sqlite"
)

// TestHelperMakeCollationDB runs in a child process (see makeCollationDB): it registers a collation,
// creates a database with an index that uses it and exits. Only the child ever knew the collation, so
// the parent (like foxsync reading Firefox's suggest.sqlite with its i18n_collate) cannot read the index.
func TestHelperMakeCollationDB(t *testing.T) {
	path := os.Getenv("FOXSYNC_TEST_COLLDB")
	if path == "" {
		t.Skip("helper process only")
	}
	if err := sqlite.RegisterCollationUtf8("i18n_collate", strings.Compare); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE t (v TEXT); CREATE INDEX t_v ON t (v COLLATE i18n_collate); INSERT INTO t VALUES ('a'), ('b')`); err != nil {
		t.Fatal(err)
	}
}

func makeCollationDB(t *testing.T, path string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperMakeCollationDB$")
	cmd.Env = append(os.Environ(), "FOXSYNC_TEST_COLLDB="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("helper: %v\n%s", err, out)
	}
}

// corruptDB is a file that starts like SQLite but is not a database any more.
func corruptDB(t *testing.T, path string) {
	t.Helper()
	b := append([]byte(sqliteMagic), make([]byte, 4000)...)
	for i := len(sqliteMagic); i < len(b); i++ {
		b[i] = byte(i*7 + 3)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUnreadableFileIsSkippedWithBaseEntryKept(t *testing.T) {
	for _, live := range []bool{false, true} {
		for _, kind := range []string{"collation", "corrupt"} {
			t.Run(kind+map[bool]string{false: "", true: "-live"}[live], func(t *testing.T) {
				dir := deferredProfile(t)
				bs, bc, bn, _ := stageLayers(t, dir, false)
				if len(bs.Deferred) != 0 {
					t.Fatal("base stage skipped something")
				}
				baseEntry, ok := findFile([]*Manifest{bc, bn}, "permissions.sqlite")
				if !ok {
					t.Fatal("base lacks permissions.sqlite")
				}
				bad := filepath.Join(dir, "permissions.sqlite")
				if err := os.Remove(bad); err != nil {
					t.Fatal(err)
				}
				if kind == "collation" {
					makeCollationDB(t, bad)
				} else {
					corruptDB(t, bad)
				}
				if err := os.WriteFile(filepath.Join(dir, "user.js"), []byte("user_pref(\"x\", 5);\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if !live {
					// A closed browser's quiet database is raw-copied (never opened). A leftover -wal
					// makes foxsync take the SQLite backup path, which is where unreadable files fail.
					if err := os.WriteFile(bad+"-wal", nil, 0o644); err != nil {
						t.Fatal(err)
					}
				}

				s, lc, ln, _ := stageLayers(t, dir, live) // must not fail the whole stage
				if got := s.DeferredPaths(); len(got) != 0 {
					t.Errorf("an unreadable file is not 'deferred until the browser closes': %v", got)
				}
				var warns []string
				warns = append(warns, s.SkippedFor(policy.Common)...)
				warns = append(warns, s.SkippedFor(policy.Native)...)
				if len(warns) != 1 || !strings.HasPrefix(warns[0], "skipped permissions.sqlite: cannot be read (") {
					t.Fatalf("warnings = %q", warns)
				}
				if kind == "collation" && !strings.Contains(warns[0], "i18n_collate") {
					t.Errorf("reason lost: %q", warns[0])
				}
				if strings.ContainsAny(warns[0], "\r\n") {
					t.Errorf("warning is not one line: %q", warns[0])
				}
				if _, ok := findFile([]*Manifest{lc, ln}, "permissions.sqlite"); ok {
					t.Error("unreadable file staged anyway")
				}
				// everything else still made it
				for _, want := range []string{"user.js", "places.sqlite", "content-prefs.sqlite"} {
					if _, ok := findFile([]*Manifest{lc, ln}, want); !ok {
						t.Errorf("%s missing", want)
					}
				}
				// previous version kept: not a deletion
				s.CarryDeferred(lc, bc, policy.Common)
				s.CarryDeferred(ln, bn, policy.Native)
				e, ok := findFile([]*Manifest{lc, ln}, "permissions.sqlite")
				if !ok || !sameEntry(e, baseEntry) {
					t.Fatalf("base entry not carried: %+v", e)
				}
				// the file index must not call this stage complete (so the fast path never hides the warning)
				if s.Index("env").Complete {
					t.Error("index complete although a file was skipped")
				}
			})
		}
	}
}

func TestUnreadableFileWithoutBaseIsAbsent(t *testing.T) {
	dir := deferredProfile(t)
	corruptDB(t, filepath.Join(dir, "permissions.sqlite"))
	s, lc, ln, _ := stageLayers(t, dir, true)
	s.CarryDeferred(lc, nil, policy.Common)
	if _, ok := findFile([]*Manifest{lc, ln}, "permissions.sqlite"); ok {
		t.Fatal("entry appeared")
	}
	if len(s.SkippedFor(policy.Common))+len(s.SkippedFor(policy.Native)) != 1 {
		t.Fatal("not reported")
	}
}

func TestPlainFileUnreadableIsSkipped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod 0 does not make a file unreadable on Windows")
	}
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	dir := deferredProfile(t)
	p := filepath.Join(dir, "xulstore.json")
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
	s, _, _, _ := stageLayers(t, dir, false)
	n := len(s.SkippedFor(policy.Common)) + len(s.SkippedFor(policy.Native))
	if n != 1 {
		t.Fatalf("skipped = %d, want 1 (%v)", n, s.Deferred)
	}
}

// places.sqlite and prefs.js carry the bookmark and pref merges: failing to read them stays fatal.
func TestUnreadablePlacesAndPrefsStayFatal(t *testing.T) {
	for _, name := range []string{"places.sqlite", "prefs.js"} {
		t.Run(name, func(t *testing.T) {
			if name == "prefs.js" && runtime.GOOS == "windows" {
				t.Skip("chmod 0 does not make a file unreadable on Windows")
			}
			if name == "prefs.js" && os.Getuid() == 0 {
				t.Skip("root reads everything")
			}
			dir := deferredProfile(t)
			p := filepath.Join(dir, name)
			if name == "places.sqlite" {
				corruptDB(t, p)
			} else if err := os.Chmod(p, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
			keys, _ := crypt.DeriveKeys(crypt.MasterKey{1})
			_ = keys
			for _, live := range []bool{false, true} {
				s, err := StageWith(dir, t.TempDir(), policy.Embedded(), StageOpts{Live: live})
				if err == nil {
					s.Cleanup()
					t.Fatalf("live=%v: unreadable %s did not fail the stage", live, name)
				}
			}
		})
	}
}

// A profile folder that cannot be read is fatal, not a warning.
func TestMissingProfileFolderStaysFatal(t *testing.T) {
	if _, err := StageWith(filepath.Join(t.TempDir(), "nope"), t.TempDir(), policy.Embedded(), StageOpts{}); err == nil {
		t.Fatal("missing profile folder staged")
	}
}
