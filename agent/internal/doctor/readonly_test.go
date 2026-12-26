package doctor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/platform"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

type fileInfoSnap struct {
	Mode  fs.FileMode
	Size  int64
	MTime int64
	Sum   string
}

// tree records every path under roots with its mode, size, modification time and content hash.
func tree(t *testing.T, roots ...string) map[string]fileInfoSnap {
	t.Helper()
	out := map[string]fileInfoSnap{}
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			fi, err := os.Lstat(p)
			if err != nil {
				return nil
			}
			s := fileInfoSnap{Mode: fi.Mode(), Size: fi.Size(), MTime: fi.ModTime().UnixNano()}
			if fi.Mode().IsRegular() {
				b, _ := os.ReadFile(p)
				h := sha256.Sum256(b)
				s.Sum = hex.EncodeToString(h[:])
			}
			out[p] = s
			return nil
		})
	}
	return out
}

func sameTree(t *testing.T, before, after map[string]fileInfoSnap, allowed ...string) {
	t.Helper()
	ok := func(p string) bool {
		for _, a := range allowed {
			if strings.HasSuffix(filepath.ToSlash(p), a) { // the allowed suffixes are written with "/"
				return true
			}
		}
		return false
	}
	for p, b := range before {
		a, there := after[p]
		switch {
		case !there:
			t.Errorf("doctor removed %s", p)
		case !reflect.DeepEqual(a, b) && !ok(p):
			t.Errorf("doctor changed %s: %+v -> %+v", p, b, a)
		}
	}
	for p := range after {
		if _, there := before[p]; !there && !ok(p) {
			t.Errorf("doctor created %s", p)
		}
	}
}

// The whole point: a run changes nothing, in the state folder, the settings folder or any browser profile, and sends the
// server nothing but reads (and the one token exchange every login needs).
func TestDoctorChangesNothingLocallyOrOnTheServer(t *testing.T) {
	r := newRig(t)
	m := r.healthy()
	// also the awkward states: a merge waiting, a resolved conflict that came back, a log, a pause marker, a note
	if err := r.st.SetFolded(m.Key(), "common", state.Folded{Base: ulid(1), Snapshot: ulid(2), BlobID: strings.Repeat("b", 64), Sealed: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	e := snapshot.ConflictEntry{Kind: "pref", Key: "k", Kept: "local", Other: json.RawMessage(`"v"`), At: 1}
	d := e
	d.Resolved = 5
	sid := r.publish("firefox", 2, []snapshot.ConflictEntry{e}, []snapshot.ConflictEntry{d})
	_ = r.st.SetBase(m.Key(), "firefox", sid)
	write(t, filepath.Join(r.st.Env.DataDir, "daemon.log"), "ts="+time.Now().UTC().Format(time.RFC3339)+" level=warn msg=\"push failed\"\n")
	write(t, filepath.Join(r.st.Env.DataDir, "master.key"), "not a key\n") // an old key file the keyring helpers would rename
	r.browsers = map[string]bool{"firefox": true, "waterfox": true}
	r.inUse[m.Path] = true

	r.realBrowserLookup()
	roots := []string{r.dir} // data, settings and every profile folder live under it
	before := tree(t, roots...)
	rep := r.run()
	if len(rep.Results) < 20 {
		t.Fatalf("the run was cut short: %d results", len(rep.Results))
	}
	sameTree(t, before, tree(t, roots...), "/data") // the folder's own time: the writability test file comes and goes
	if w := r.writes(); len(w) != 0 {
		t.Fatalf("doctor sent writing requests: %v", w)
	}
	for _, q := range r.reqs {
		if !strings.HasPrefix(q, "GET ") && q != "POST /api/token" {
			t.Fatalf("unexpected request %s", q)
		}
	}
}

// When the server rotates the refresh token, the new one is on disk (the old one is spent) and nothing else changed.
func TestRotatedRefreshTokenIsPersistedAndNothingElseChanges(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.rotate = true
	before := tree(t, r.dir)
	rep := r.run()
	r.want(rep, "server.login", Pass)
	b, err := os.ReadFile(filepath.Join(r.st.Env.DataDir, "refresh_token"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(b)); got != "fsr_"+strings.Repeat("0", 42)+"1" {
		t.Fatalf("the rotated token must be stored, got %q", got)
	}
	checkPrivate(t, filepath.Join(r.st.Env.DataDir, "refresh_token"))
	if r.nrot != 1 {
		t.Fatalf("exactly one exchange expected, got %d", r.nrot)
	}
	sameTree(t, before, tree(t, r.dir), "/data/refresh_token", "/data") // the data folder itself: the atomic rename of the token
	if w := r.writes(); len(w) != 0 {
		t.Fatalf("%v", w)
	}
}

// A computer with no foxsync folders at all gets none from doctor, and no lock file is created for the probe.
func TestNothingIsCreatedWhereNothingExists(t *testing.T) {
	r := newRig(t)
	if err := os.RemoveAll(r.st.Env.DataDir); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(r.st.Env.ConfigDir); err != nil {
		t.Fatal(err)
	}
	r.env.ProbeLock = nil // the real probe
	r.realBrowserLookup()
	before := tree(t, r.dir)
	rep := r.run()
	r.want(rep, "server.enrolled", Fail)
	sameTree(t, before, tree(t, r.dir))
	for _, d := range []string{r.st.Env.DataDir, r.st.Env.ConfigDir} {
		if _, err := os.Stat(d); err == nil {
			t.Fatalf("doctor created %s", d)
		}
	}
}

// The probe of a single-instance lock must not take it: a program that starts at that moment must still get it.
func TestProbingTheDaemonLockDoesNotTakeIt(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.ProbeLock = nil                      // the real probe
	unlock, err := r.st.TryLock("daemon.lock") // the "background sync" holds it
	if err != nil {
		t.Fatal(err)
	}
	if platform.ProbeLock(filepath.Join(r.st.Env.DataDir, "daemon.lock")) == platform.LockUnknown {
		unlock()
		t.Skip("this system cannot probe locks without taking them")
	}
	rep := r.run()
	r.want(rep, "install.background_sync", Pass)
	if x := r.one(rep, "install.background_sync"); !strings.Contains(x.Message, "is running") {
		t.Fatalf("%+v", x)
	}
	unlock()
	// nobody holds it now: doctor says so, and a program that wants the lock right after still gets it
	_ = r.st.SetTime("sync", "device", 0)
	rep = r.run()
	if runtime.GOOS == "windows" {
		// a free LockFileEx lock proves nothing (platform/probe_windows.go): doctor must say it cannot tell, never "running"
		if x := r.want(rep, "install.background_sync", Warn); !strings.Contains(x.Message, "cannot be told") {
			t.Fatalf("%+v", x)
		}
	} else {
		r.want(rep, "install.background_sync", Fail)
	}
	u2, err := r.st.TryLock("daemon.lock")
	if err != nil {
		t.Fatalf("the lock was left taken by doctor: %v", err)
	}
	u2()
}

// The old single master.key is read where the normal helper would adopt it into keyring.json and rename it.
func TestKeyringReadWithoutMigrating(t *testing.T) {
	r := newRig(t)
	r.healthy()
	if err := os.Remove(filepath.Join(r.st.Env.DataDir, "keyring.json")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(r.st.Env.DataDir, "master.key"), crypt.EncodeRecovery(r.mk)+"\n")
	r.profiles[0]["key_id"] = crypt.LegacyKeyID
	before := tree(t, r.dir)
	rep := r.run()
	r.want(rep, "server.keys", Pass)             // the old key is found...
	sameTree(t, before, tree(t, r.dir), "/data") // ...and left exactly where it was
}

// realBrowserLookup uses doctor's own lookup of installed browsers, on a computer whose only browser tool is a flatpak
// that creates folders in the home directory whenever it is run, as `flatpak info` does.
func (r *rig) realBrowserLookup() {
	r.t.Helper()
	bin := r.t.TempDir()
	script := "#!/bin/sh\n/bin/mkdir -p \"$HOME/.local/share/flatpak/repo\" \"$HOME/.cache/flatpak\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "flatpak"), []byte(script), 0o755); err != nil {
		r.t.Fatal(err)
	}
	r.t.Setenv("PATH", bin)
	r.t.Setenv("HOME", r.home)
	r.t.Setenv("XDG_DATA_HOME", "")
	for _, v := range []string{"FIREFOX", "WATERFOX", "CHROMIUM", "CHROME", "BRAVE", "VIVALDI", "EDGE"} {
		r.t.Setenv("FOXSYNC_"+v, "")
	}
	r.env.Installed = nil
}
