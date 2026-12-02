package discover

import (
	"bufio"
	"database/sql"
	"fmt"
	_ "modernc.org/sqlite"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProfilesIni(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".mozilla", "firefox")
	abs := filepath.Join(home, "elsewhere", "abs-profile")
	write(t, filepath.Join(root, "profiles.ini"), fmt.Sprintf(`[Install4F96D1932A9F858E]
Default=rel.default-release
Locked=1

[Profile2]
Name=absolute
IsRelative=0
Path=%s

[Profile1]
Name=work
IsRelative=1
Path=rel.work

[Profile0]
Name=default-release
IsRelative=1
Path=rel.default-release
Default=1

[General]
StartWithLastProfile=1
`, abs))
	os.MkdirAll(filepath.Join(root, "rel.default-release"), 0o755)
	os.MkdirAll(filepath.Join(root, "rel.work"), 0o755)
	os.MkdirAll(abs, 0o755)
	write(t, filepath.Join(root, "rel.work", "compatibility.ini"), "[Compatibility]\nLastVersion=128.0_20240101/20240101\nLastPlatformDir=/usr/lib/firefox\n")

	wroot := filepath.Join(home, ".waterfox")
	write(t, filepath.Join(wroot, "profiles.ini"), "[Profile0]\nName=wf\nIsRelative=1\nPath=wf.default\n")
	write(t, filepath.Join(wroot, "installs.ini"), "[ABCDEF]\nDefault=wf.default\nLocked=1\n")
	os.MkdirAll(filepath.Join(wroot, "wf.default"), 0o755)

	ps, err := Discover(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 4 {
		t.Fatalf("got %d profiles: %+v", len(ps), ps)
	}
	by := map[string]Profile{}
	for _, p := range ps {
		by[p.Family+":"+p.Name] = p
	}
	if p := by["firefox:absolute"]; p.Path != abs || !p.Exists || p.Default {
		t.Errorf("absolute: %+v", p)
	}
	if p := by["firefox:work"]; p.Path != filepath.Join(root, "rel.work") || p.Default || p.LastVersion == "" {
		t.Errorf("work: %+v", p)
	}
	if p := by["firefox:default-release"]; !p.Default {
		t.Errorf("default-release not default: %+v", p)
	}
	if p := by["waterfox:wf"]; !p.Default || p.Family != Waterfox {
		t.Errorf("waterfox: %+v", p)
	}
}

func TestInUseLockSymlink(t *testing.T) {
	dir := t.TempDir()
	if in, _ := InUse(dir); in {
		t.Fatal("empty dir in use")
	}
	lock := filepath.Join(dir, "lock")
	// live pid on this host
	os.Symlink(fmt.Sprintf("127.0.0.1+%d", os.Getpid()), lock)
	if in, why := InUse(dir); !in {
		t.Fatalf("live pid not detected (%s)", why)
	}
	os.Remove(lock)
	// stale lock: pid that cannot exist
	os.Symlink("127.0.0.1+999999999", lock)
	if in, _ := InUse(dir); in {
		t.Fatal("stale lock reported in use")
	}
	os.Remove(lock)
	// foreign host: conservative
	os.Symlink("203.0.113.9+4242", lock)
	if in, _ := InUse(dir); !in {
		t.Fatal("foreign-host lock should count as in use")
	}
}

func TestHelperHoldLock(t *testing.T) {
	file := os.Getenv("FOXSYNC_TEST_HOLD")
	if file == "" {
		t.Skip("helper process only")
	}
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fl := syscall.Flock_t{Type: syscall.F_WRLCK}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &fl); err != nil {
		t.Fatal(err)
	}
	fmt.Println("locked")
	time.Sleep(30 * time.Second)
}

func TestInUseParentlock(t *testing.T) {
	dir := t.TempDir()
	pl := filepath.Join(dir, ".parentlock")
	os.WriteFile(pl, nil, 0o600)
	if in, _ := InUse(dir); in {
		t.Fatal("unlocked .parentlock reported in use")
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperHoldLock")
	cmd.Env = append(os.Environ(), "FOXSYNC_TEST_HOLD="+pl)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		if sc.Text() == "locked" {
			break
		}
	}
	if in, why := InUse(dir); !in {
		t.Fatalf("held .parentlock not detected (%s)", why)
	}
	cmd.Process.Kill()
	cmd.Wait()
	if in, _ := InUse(dir); in {
		t.Fatal("lock still reported after holder died")
	}
}

func TestInUseFirefoxLockFormat(t *testing.T) {
	// Firefox writes "<ip>:+<pid>"
	dir := t.TempDir()
	os.Symlink(fmt.Sprintf("127.0.0.1:+%d", os.Getpid()), filepath.Join(dir, "lock"))
	if in, _ := InUse(dir); !in {
		t.Fatal("live <ip>:+<pid> lock not recognised")
	}
	os.Remove(filepath.Join(dir, "lock"))
	os.Symlink("127.0.0.1:+999999999", filepath.Join(dir, "lock"))
	if in, _ := InUse(dir); in {
		t.Fatal("stale <ip>:+<pid> lock reported in use")
	}
}

// ---- profile groups (selectable profiles) ----

func walkFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	m := map[string]string{}
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			m[p] = fmt.Sprintf("%d:%x", fi.Size(), b)
		}
		return nil
	})
	return m
}

// ownerLayout reproduces the owner's ~/.waterfox (Waterfox 6 on Firefox 153) exactly.
func ownerLayout(t *testing.T, home string) string {
	t.Helper()
	root := filepath.Join(home, ".waterfox")
	write(t, filepath.Join(root, "profiles.ini"), `[General]
StartWithLastProfile=1
Version=2

[Profile1]
Name=68-edition-default
IsRelative=1
Path=p37h4hqr.68-edition-default
Default=1

[Profile0]
Name=default-release
IsRelative=1
Path=5mtq7rkm.default-release
StoreID=8df0e124
ShowSelector=1

[Install2AEECB27E640F2AD]
Default=5mtq7rkm.default-release
Locked=1
`)
	write(t, filepath.Join(root, "installs.ini"), "[2AEECB27E640F2AD]\nDefault=5mtq7rkm.default-release\nLocked=1\n")
	for _, d := range []string{"5mtq7rkm.default-release", "N4b5vZhb.Profile 1", "p37h4hqr.68-edition-default", "R5zF8VMS.Profile 2"} {
		write(t, filepath.Join(root, d, "prefs.js"), `user_pref("toolkit.profiles.storeID", "8df0e124");`+"\n")
	}
	os.MkdirAll(filepath.Join(root, "extensions"), 0o755)

	store := filepath.Join(root, "Profile Groups", "8df0e124.sqlite")
	os.MkdirAll(filepath.Dir(store), 0o755)
	db, err := sql.Open("sqlite", "file:"+store)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`PRAGMA journal_mode=WAL`,
		`CREATE TABLE Profiles (id INTEGER PRIMARY KEY, path TEXT NOT NULL, name TEXT NOT NULL, avatar TEXT NOT NULL DEFAULT '', themeId TEXT NOT NULL DEFAULT '')`,
		`INSERT INTO Profiles (id, path, name) VALUES (1,'5mtq7rkm.default-release','User'), (2,'N4b5vZhb.Profile 1','Alice admin'), (3,'R5zF8VMS.Profile 2','Profile 2')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestProfileGroups(t *testing.T) {
	home := t.TempDir()
	root := ownerLayout(t, home)
	// a browser holding the store open: -shm present, -wal empty (as on the owner's machine)
	keep, err := sql.Open("sqlite", "file:"+filepath.Join(root, "Profile Groups", "8df0e124.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer keep.Close()
	keep.SetMaxOpenConns(1)
	var n int
	if err := keep.QueryRow(`SELECT count(*) FROM Profiles`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(filepath.Join(root, "Profile Groups"))
	t.Logf("store dir: %d entries", len(ents))
	before := walkFiles(t, root)

	ps, err := Discover(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	after := walkFiles(t, root)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("discovery changed files under the root:\nbefore %v\nafter  %v", keys(before), keys(after))
	}
	var got []string
	for _, p := range ps {
		got = append(got, p.Family+"|"+p.Name+"|"+p.Group+"|"+filepath.Base(p.Path)+fmt.Sprint("|", p.Default))
	}
	want := []string{
		"waterfox|User|8df0e124|5mtq7rkm.default-release|true",
		"waterfox|Alice admin|8df0e124|N4b5vZhb.Profile 1|false",
		"waterfox|Profile 2|8df0e124|R5zF8VMS.Profile 2|false",
		"waterfox|68-edition-default||p37h4hqr.68-edition-default|true",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func keys(m map[string]string) []string {
	var k []string
	for p := range m {
		k = append(k, p)
	}
	sort.Strings(k)
	return k
}

func TestProfileGroupWALAndAbsolutePath(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".waterfox")
	abs := filepath.Join(home, "elsewhere", "abs.prof")
	os.MkdirAll(abs, 0o755)
	os.MkdirAll(filepath.Join(root, "rel.prof"), 0o755)
	write(t, filepath.Join(root, "profiles.ini"), "[General]\nVersion=2\n")
	store := filepath.Join(root, "Profile Groups", "abcd1234.sqlite") // not named in profiles.ini
	os.MkdirAll(filepath.Dir(store), 0o755)
	db, _ := sql.Open("sqlite", "file:"+store)
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`PRAGMA journal_mode=WAL`, `PRAGMA wal_autocheckpoint=0`,
		`CREATE TABLE Profiles (id INTEGER PRIMARY KEY, path TEXT, name TEXT)`,
		`INSERT INTO Profiles VALUES (1,'rel.prof','Rel'),(2,'` + abs + `','Abs'),(3,'gone.prof','Gone')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	defer db.Close() // connection stays open: rows live in a non-empty -wal
	if fi, err := os.Stat(store + "-wal"); err != nil || fi.Size() == 0 {
		t.Fatalf("test needs a non-empty -wal: %v", err)
	}
	before := walkFiles(t, root)
	ps, _ := Discover(home, nil)
	if !reflect.DeepEqual(before, walkFiles(t, root)) {
		t.Fatal("files changed")
	}
	if len(ps) != 2 || ps[0].Name != "Rel" || ps[1].Name != "Abs" || ps[1].Path != abs || ps[0].Group != "abcd1234" {
		t.Fatalf("got %+v", ps)
	}
}
