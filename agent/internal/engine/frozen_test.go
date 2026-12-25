package engine

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"foxsync/internal/api"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// ---- a head that cannot be fetched is not an empty head (DESIGN section 61) ----

// headBlob is the manifest blob of the current head of the common layer.
func (s *stickRig) headBlob() string { return s.ms.snaps[s.head()]["manifest_blob"].(string) }

func dropCache(t *testing.T, e *Engine) {
	t.Helper()
	if err := os.RemoveAll(e.St.BlobCacheDir()); err != nil {
		t.Fatal(err)
	}
}

var transientFaults = map[string]func(w http.ResponseWriter){
	"connection closed": func(w http.ResponseWriter) {
		c, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = c.Close()
		}
	},
	"server error": func(w http.ResponseWriter) { w.WriteHeader(503); _, _ = w.Write([]byte(`{"error":"overloaded"}`)) },
	"forbidden":    func(w http.ResponseWriter) { w.WriteHeader(403); _, _ = w.Write([]byte(`{"error":"nope"}`)) },
}

// failPath makes every request whose path contains part fail; n > 0 limits it to the first n.
func (s *stickRig) failPath(part string, n int, fault func(w http.ResponseWriter)) (stop func()) {
	s.ms.setFail(func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.Contains(r.URL.Path, part) {
			return false
		}
		if n > 0 {
			if n--; n == 0 {
				part = "\x00"
			}
		}
		fault(w)
		return true
	})
	return func() { s.ms.setFail(nil) }
}

func TestHeadThatCannotBeFetchedStopsTheCommit(t *testing.T) {
	for name, fault := range transientFaults {
		for _, what := range []string{"manifest", "snapshot"} {
			t.Run(name+"/"+what, func(t *testing.T) {
				r := newOldRig(t)
				s := r.stick
				r.sync(s.a, s.ma)
				head, want := s.head(), r.frozen(s.head())
				dropCache(t, s.a)
				part := "/api/blobs/" + s.headBlob()
				if what == "snapshot" {
					part = "/api/snapshots/" + head
				}
				stop := s.failPath(part, 0, fault)
				_, err := s.a.MakeCurrent(s.ctx, s.ma.LogicalID, "common", r.early)
				setPWPref(t, s.ma, "mine")
				_, err2 := s.a.UseLocal(s.ctx, s.ma.LogicalID)
				stop()
				if err == nil || err2 == nil {
					t.Errorf("committed over a head that was never read: make current %v, use local %v", err, err2)
				}
				if s.head() != head {
					t.Errorf("the head moved; entries now %q, were %q", r.frozen(s.head()), want)
				}
			})
		}
	}
}

// One failed download must not cost the head's conflict lists either: nothing is committed.
func TestOneFailedHeadDownloadStopsMakeCurrent(t *testing.T) {
	r := newOldRig(t)
	s := r.stick
	r.sync(s.a, s.ma)
	head := s.head()
	dropCache(t, s.a)
	stop := s.failPath("/api/blobs/"+s.headBlob(), 3, transientFaults["server error"]) // the client's three tries
	_, err := s.a.MakeCurrent(s.ctx, s.ma.LogicalID, "common", r.early)
	stop()
	if err == nil || s.head() != head {
		t.Errorf("err=%v, head moved=%v", err, s.head() != head)
	}
}

// Gone or damaged: replacing the head is the way out.
func TestUnreadableHeadCanBeReplaced(t *testing.T) {
	for _, how := range []string{"gone", "damaged"} {
		t.Run(how, func(t *testing.T) {
			r := newOldRig(t)
			s := r.stick
			r.sync(s.a, s.ma)
			head := s.head()
			dropCache(t, s.a)
			if how == "gone" {
				delete(s.ms.blobs, s.headBlob())
			} else {
				s.ms.blobs[s.headBlob()] = []byte("not an encrypted manifest")
			}
			if _, err := s.a.MakeCurrent(s.ctx, s.ma.LogicalID, "common", r.early); err != nil {
				t.Fatal(err)
			}
			if s.head() == head {
				t.Error("nothing was committed")
			}
		})
	}
}

func TestBaseThatCannotBeFetchedStopsUseLocal(t *testing.T) {
	r := newOldRig(t)
	s := r.stick
	r.sync(s.a, s.ma)
	base := s.head()
	setPWPref(t, s.b.Cfg.Mappings[0], "b-new") // B moves the head, so A's base is not the head
	r.sync(s.b, s.mb)
	head := s.head()
	dropCache(t, s.a)
	stop := s.failPath("/api/blobs/"+s.ms.snaps[base]["manifest_blob"].(string), 0, transientFaults["server error"])
	_, err := s.a.UseLocal(s.ctx, s.ma.LogicalID)
	stop()
	if err == nil || s.head() != head {
		t.Errorf("err=%v, head moved=%v", err, s.head() != head)
	}
}

func TestUnreadableBaseListIsNotNeverSynced(t *testing.T) {
	t.Parallel()
	s := newStickRig(t)
	if err := os.WriteFile(filepath.Join(s.a.St.Env.DataDir, "bases.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if need, err := s.a.NeedsFirstTransfer(s.ctx, s.ma, 0); err == nil {
		t.Errorf("need=%v without an error", need)
	}
}

func TestPendingBookmarksWaitWhenTheHeadCannotBeFetched(t *testing.T) {
	t.Parallel()
	s := newStickRig(t)
	writePlaces(t, s.ma, true)
	head := s.head()
	dropCache(t, s.a)
	stop := s.failPath("/api/blobs/"+s.headBlob(), 0, transientFaults["server error"])
	defer stop()
	tree, err := s.a.mergedPendingBookmarks(s.ctx, s.ma, head)
	if err == nil {
		t.Errorf("no error (tree %v): the bookmarks added meanwhile would be replaced", tree != nil)
	}
}

// ---- a carried blob the server no longer has ----

// frozenStorageChunk is a chunk of one file of the add-on's storage in the head.
func (r *pwRig) frozenStorageChunk() string {
	r.t.Helper()
	var f struct {
		Storage map[string]snapshot.FileEntry `json:"storage"`
	}
	if err := json.Unmarshal([]byte(r.frozen(r.stick.head())), &f); err != nil {
		r.t.Fatal(err)
	}
	for k, e := range f.Storage {
		if strings.HasSuffix(k, pwDB) {
			return e.Chunks[0]
		}
	}
	r.t.Fatal("setup: no storage file")
	return ""
}

func TestMissingFrozenBlobDoesNotBlockCommits(t *testing.T) {
	for _, path := range []string{"push", "merge", "make current", "use local", "resolve"} {
		for _, cached := range []bool{false, true} {
			name := path
			if cached {
				name += ", still cached"
			}
			t.Run(name, func(t *testing.T) {
				r := newOldRig(t)
				s := r.stick
				s.ms.strict = true
				r.sync(s.a, s.ma)
				r.sync(s.b, s.mb)
				if path == "resolve" {
					setK(t, s.ma, "ka", 0)
					r.sync(s.a, s.ma)
					setK(t, s.mb, "kb", 0)
					r.sync(s.b, s.mb)
					r.sync(s.a, s.ma)
					if len(s.open(t, s.a)) != 1 {
						t.Fatal("setup: no conflict")
					}
				}
				want := r.frozen(s.head())
				id := r.frozenStorageChunk()
				ct := s.ms.blobs[id]
				delete(s.ms.blobs, id)
				dropCache(t, s.a)
				if cached {
					s.a.cacheBlob(id, ct)
				}
				head := s.head()
				switch path {
				case "push":
					setPWPref(t, s.ma, "next")
					r.sync(s.a, s.ma)
				case "merge":
					// B moves the head first, so A merges
					writePrefs(t, s.mb, `"k", "a2"`, `"shared.pref", "from B"`)
					s.ms.blobs[id] = ct
					r.sync(s.b, s.mb)
					delete(s.ms.blobs, id)
					head = s.head()
					wrPW(t, s.ma.Path, "chrome/userChrome.css", "/* A */")
					r.sync(s.a, s.ma)
				case "make current":
					if _, err := s.a.MakeCurrent(s.ctx, s.ma.LogicalID, "common", r.early); err != nil {
						t.Fatal(err)
					}
				case "use local":
					setPWPref(t, s.ma, "mine")
					if _, err := s.a.UseLocal(s.ctx, s.ma.LogicalID); err != nil {
						t.Fatal(err)
					}
				case "resolve":
					s.resolve(t, s.a, "keep_current")
				}
				if s.head() == head {
					t.Fatal("nothing was committed")
				}
				got := r.frozen(s.head())
				if cached {
					if got != want {
						t.Errorf("entries changed:\n got  %s\n want %s", got, want)
					}
					if _, ok := s.ms.blobs[id]; !ok {
						t.Error("the cached blob was not uploaded again")
					}
					return
				}
				// the add-on's storage goes as a whole, never in part: an older agent leaves its folder alone then
				if strings.Contains(got, `"storage":`) || !strings.Contains(got, `browser-extension-data/`) {
					t.Errorf("entries: %s", got)
				}
				asOld(func() { r.sync(s.b, s.mb) })
				checkPWData(t, "the older agent keeps its data", s.mb, pwUUID["B"], "SECRET-B")
			})
		}
	}
}

// ---- reviewer's survivors ----

// Resolving a conflict (a commit of its own path) carries the entries.
func TestResolveCarriesFrozenEntries(t *testing.T) {
	r := newOldRig(t)
	s := r.stick
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	setK(t, s.ma, "ka", 0)
	r.sync(s.a, s.ma)
	setK(t, s.mb, "kb", 0)
	r.sync(s.b, s.mb)
	want := r.frozen(s.head())
	s.resolve(t, s.a, "keep_current")
	if got := r.frozen(s.head()); got != want {
		t.Errorf("entries changed:\n got  %s\n want %s", got, want)
	}
}

// While a merge waits for the browser to close, the server goes back to the version this computer has as its base (restored
// from a backup). Nothing is committed on it: the sync says so, and choosing this computer's version is the way out.
func TestAHeadThatWentBackIsRefusedWhileAMergeWaits(t *testing.T) {
	r := newOldRig(t)
	s := r.stick
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	release := holdProfileOpen(t, s.mb.Path)
	base, _ := s.b.St.Base(s.mb.Key(), "common")
	setPWPref(t, s.ma, "from-a")
	r.sync(s.a, s.ma)
	wrPW(t, s.mb.Path, "chrome/userChrome.css", "/* B */")
	r.sync(s.b, s.mb)
	if m, _ := s.b.loadFolded(s.mb, "common", base); m == nil {
		t.Fatal("setup: no folded base")
	}
	want := r.frozen(base)
	s.ms.heads[s.mb.LogicalID+"/common"] = base
	wrPW(t, s.mb.Path, "chrome/userChrome.css", "/* B again */")
	for range 2 {
		if _, refused := IsRollback(s.b.SyncProfile(s.ctx, s.mb).Err); !refused || s.head() != base {
			t.Fatalf("refused %v, committed %v", refused, s.head() != base)
		}
	}
	release()
	if _, err := s.b.UseLocal(s.ctx, s.mb.LogicalID); err != nil {
		t.Fatal(err)
	}
	if s.head() == base {
		t.Fatal("nothing was committed")
	}
	if got := r.frozen(s.head()); got != want {
		t.Errorf("entries changed:\n got  %s\n want %s", got, want)
	}
	if b, _ := os.ReadFile(filepath.Join(s.mb.Path, "chrome/userChrome.css")); string(b) != "/* B again */" {
		t.Errorf("this computer's change: %q", b)
	}
	r.sync(s.b, s.mb)
}

// A computer whose base is gone from the server merges like a first transfer: the head's entries are carried, its own
// data is neither uploaded nor touched.
func TestLostBaseMergeCarriesFrozenEntries(t *testing.T) {
	r := newOldRig(t)
	s := r.stick
	r.sync(s.a, s.ma)
	r.sync(s.b, s.mb)
	base, _ := s.b.St.Base(s.mb.Key(), "common")
	setPWPref(t, s.ma, "from-a")
	r.sync(s.a, s.ma)
	want := r.frozen(s.head())
	delete(s.ms.snaps, base)
	wrPW(t, s.mb.Path, "chrome/userChrome.css", "/* B */")
	head := s.head()
	r.sync(s.b, s.mb)
	if s.head() == head {
		t.Fatal("nothing was committed")
	}
	if got := r.frozen(s.head()); got != want {
		t.Errorf("entries changed:\n got  %s\n want %s", got, want)
	}
	r.checkBoth("after the lost base")
	assertNotUploaded(t, s, "SECRET-B ")
}

func assertNotUploaded(t *testing.T, s *stickRig, mark string) {
	t.Helper()
	for id, blob := range s.ms.blobs {
		if pt, err := s.a.Keys.OpenBlob(id, blob); err == nil && bytes.Contains(pt, []byte(mark)) {
			t.Errorf("uploaded: %q", pt)
		}
	}
}

// ---- the local backup ----

func TestBackupHoldsPasswordManagerData(t *testing.T) {
	r := newOldRig(t)
	s := r.stick
	r.sync(s.a, s.ma)
	res, err := s.b.RestoreProfile(s.ctx, s.mb, RestoreOpts{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(res.Backup)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		got[h.Name] = string(b)
	}
	for _, rel := range pwData(pwUUID["B"]) {
		if want := "SECRET-B " + filepath.Base(rel); got[rel] != want {
			t.Errorf("backup %s = %q, want %q", rel, got[rel], want)
		}
	}
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{res.Backup: 0o600, s.b.St.BackupDir(): 0o700} {
			if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
				t.Errorf("%s: mode %v, %v", p, fi.Mode().Perm(), err)
			}
		}
	}
	setPWPref(t, s.mb, "after-restore")
	r.sync(s.b, s.mb)
	assertNotUploaded(t, s, "SECRET-B ")
}

// ---- what the person is told ----

func TestFirstTransferSaysWhereToSignIn(t *testing.T) {
	r := newOldRig(t)
	s := r.stick
	srv := httptest.NewServer(s.ms.handler(t))
	defer srv.Close()
	d, md := newDevice(t, srv, s.a.Keys, "D")
	tr, err := d.FirstTransfer(s.ctx, md, state.TransferAdopt)
	if err != nil {
		t.Fatal(err)
	}
	if want := pwID + ": sign in on this computer"; len(tr.SignIn) != 1 || tr.SignIn[0] != want {
		t.Errorf("notices %q, want %q", tr.SignIn, want)
	}
	c, mc := newDevice(t, srv, s.a.Keys, "C")
	installPW(t, mc, pwUUID["C"], "orig", "SECRET-C")
	tr, err = c.FirstTransfer(s.ctx, mc, state.TransferMerge)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.SignIn) != 0 {
		t.Errorf("a computer that has the data is told to sign in: %q", tr.SignIn)
	}
}

// A head in a format of a later foxsync is not damaged: no way of committing may replace it.
func TestNewerFormatIsNeverReplaced(t *testing.T) {
	t.Parallel()
	s := newStickRig(t)
	if err := s.a.SyncProfile(s.ctx, s.ma).Err; err != nil {
		t.Fatal(err)
	}
	early := s.head()
	setPWPref(t, s.ma, "second")
	if err := s.a.SyncProfile(s.ctx, s.ma).Err; err != nil {
		t.Fatal(err)
	}
	head := s.head()
	raw := []byte(`{"v":9,"files":"no longer a map"}`) // the rest does not decode here
	ct, err := s.a.Keys.SealBlob(raw)
	if err != nil {
		t.Fatal(err)
	}
	id := s.a.Keys.BlobID(raw)
	s.ms.blobs[id] = ct
	next := maps.Clone(s.ms.snaps[head]) // a later foxsync on another computer sent it, on top of what this one has
	head = "01M0000000000000000000000Z"
	next["id"], next["manifest_blob"], next["parent_id"] = head, id, s.head()
	s.ms.snaps[head], s.ms.heads[s.ma.LogicalID+"/common"] = next, head
	dropCache(t, s.a)
	setPWPref(t, s.ma, "third")
	tries := map[string]func() error{
		"make current": func() error { _, err := s.a.MakeCurrent(s.ctx, s.ma.LogicalID, "common", early); return err },
		"use local":    func() error { _, err := s.a.UseLocal(s.ctx, s.ma.LogicalID); return err },
		"sync":         func() error { return s.a.SyncProfile(s.ctx, s.ma).Err },
	}
	for name, try := range tries {
		err := try()
		var newer *snapshot.NewerFormatError
		if !errors.As(err, &newer) || strings.Contains(err.Error(), "try again later") {
			t.Errorf("%s: %v", name, err)
		}
		if s.head() != head {
			t.Fatalf("%s replaced a head of a newer format", name)
		}
	}
}

func TestOnlyTheServersOwn404ProvesThatDataIsGone(t *testing.T) {
	t.Parallel()
	for code, want := range map[string]bool{"snapshot_not_found": true, "blob_not_found": true, "not_found": false, "": false} {
		if got := snapshotUnreadable(&api.APIError{Status: 404, Code: code}); got != want {
			t.Errorf("404 %q: %v", code, got)
		}
	}
}
