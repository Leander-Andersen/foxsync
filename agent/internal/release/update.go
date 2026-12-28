package release

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/platform"
)

// Updater fetches, verifies and installs releases from one server.
type Updater struct {
	Server  string            // origin, e.g. https://foxsync.isame12.no
	Key     ed25519.PublicKey // nil: use the embedded key
	Current string            // running version
	File    string            // release file name (default: FileName())
	Exe     string            // binary to replace (default: the running executable)
	Client  *http.Client

	// Floor returns the highest min_version this computer has ever seen in a signed manifest ("" if none);
	// RaiseFloor stores a new one (only ever upwards). Nil: no floor is kept (tests, --server probes).
	Floor      func() string
	RaiseFloor func(version string)
	// Target is what the server announced with the last manifest (nil: an old server, nothing announced).
	Target *api.Target
	// Before runs ahead of the manifest fetch (nil: nothing). The commands use it to ask the server one authenticated
	// question first, so that the channel the server announces (it may have changed) is echoed on the manifest fetch.
	Before func(ctx context.Context)
	// Restore: a user asked (foxsync update, the GUI), so a missing window-less program is put back. The background sync
	// leaves it false.
	Restore bool

	// Observe is told how each step of an update ended: "check", "download" or "place" (nil: nobody). For the
	// detailed diagnostics.
	Observe func(step string, took time.Duration, bytes int64, err error)
}

// ErrProgramMissing: a program file of the install is not there (an antivirus program, say).
var ErrProgramMissing = errors.New("a foxsync program file is missing")

func (u *Updater) observe(step string, start time.Time, bytes int64, err error) {
	if u.Observe != nil {
		u.Observe(step, time.Since(start), bytes, err)
	}
}

// missingProgram reports whether the program, or on Windows its window-less partner, is not there.
func (u *Updater) missingProgram() bool {
	exe, err := u.exe()
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	files := []string{exe}
	if companionOf(u.fileName()) != "" {
		files = append(files, filepath.Join(filepath.Dir(exe), platform.GUIName))
	}
	for _, f := range files {
		if _, err := os.Stat(f); errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

// floor is the floor in force: the remembered one (u.Floor) and the one compiled into this build, whichever is higher.
func (u *Updater) floor() string {
	if u.Floor == nil {
		return EffectiveFloor("")
	}
	return EffectiveFloor(u.Floor())
}

func (u *Updater) raiseFloor(v string) {
	if u.RaiseFloor != nil && v != "" {
		u.RaiseFloor(v)
	}
}

func (u *Updater) client() *http.Client {
	if u.Client != nil {
		return u.Client
	}
	return &http.Client{
		Timeout: 10 * time.Minute,
		// a release is only ever served from the configured origin: no redirects
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (u *Updater) key() (ed25519.PublicKey, error) {
	if u.Key != nil {
		return u.Key, nil
	}
	return EmbeddedKey()
}

func (u *Updater) get(ctx context.Context, path string, max int64) ([]byte, error) {
	b, _, err := u.getH(ctx, path, max)
	return b, err
}

func (u *Updater) getH(ctx context.Context, path string, max int64) ([]byte, http.Header, error) {
	base, err := api.ParseServer(u.Server)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", base.String()+path, nil)
	if err != nil {
		return nil, nil, err
	}
	api.SetClientHeaders(req)
	res, err := u.client().Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, nil, fmt.Errorf("GET %s: HTTP %d", path, res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(b)) > max {
		return nil, nil, fmt.Errorf("GET %s: response too large", path)
	}
	return b, res.Header, nil
}

// Fetch downloads the manifest and its signature and verifies it. A placeholder key, a missing or
// wrong signature and a malformed manifest are all errors: nothing unsigned is ever trusted.
func (u *Updater) Fetch(ctx context.Context) (*Manifest, error) {
	start := time.Now()
	m, err := u.fetch(ctx)
	seen := err
	if seen == nil && u.Observe != nil && u.missingProgram() {
		seen = ErrProgramMissing
	}
	u.observe("check", start, 0, seen)
	return m, err
}

func (u *Updater) fetch(ctx context.Context) (*Manifest, error) {
	pub, err := u.key()
	if err != nil {
		return nil, err
	}
	if u.Before != nil {
		u.Before(ctx)
	}
	mb, hdr, err := u.getH(ctx, "/agent/manifest.json", 64<<10)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest: %w", err)
	}
	u.Target = nil
	if t, ok := api.ParseTarget(hdr); ok {
		u.Target = &t
		api.NoteTarget(hdr)
	}
	sb, err := u.get(ctx, "/agent/manifest.json.sig", 4<<10)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest signature: %w", err)
	}
	if err := Verify(pub, mb, sb); err != nil {
		// The manifest and its signature are two requests and the server works out the target for each: across a target
		// change (a new beta build, a lock) the two can name different versions. Ask for the signature of exactly the
		// version this manifest names (the per-version copy) before calling it a bad signature.
		pm, perr := ParseManifest(mb) // untrusted until verified: only its validated version is used for the path
		if perr != nil {
			return nil, err
		}
		sb2, gerr := u.get(ctx, "/agent/"+pm.Version+"/manifest.json.sig", 4<<10)
		if gerr != nil || Verify(pub, mb, sb2) != nil {
			return nil, err
		}
	}
	m, err := ParseManifest(mb)
	if err != nil {
		return nil, err
	}
	// the server announced which version it wants; a signed manifest of another version is not what was asked for
	if u.Target != nil && u.Target.Version != m.Version {
		return nil, fmt.Errorf("%w (announced %s, manifest %s)", ErrTargetMismatch, u.Target.Version, m.Version)
	}
	// remember the highest floor ever seen, then refuse a manifest below it (AS-7: no old signed release can come back)
	u.raiseFloor(m.MinVersion)
	if f := u.floor(); f != "" {
		if c, err := Compare(m.Version, f); err == nil && c < 0 {
			return nil, fmt.Errorf("%w: %s is older than %s", ErrBelowFloor, m.Version, f)
		}
	}
	return m, nil
}

// Assess decides what to do with a verified manifest (the one Fetch returned, the server's target).
func (u *Updater) Assess(m *Manifest) (*Assessment, error) {
	rb := u.Target != nil && u.Target.Rollback
	a := &Assessment{Current: u.Current, Target: m.Version, Rollback: rb, Locked: u.Target != nil && u.Target.Locked, Floor: u.floor(), MinVersion: m.MinVersion, PublishedAt: m.PublishedAt}
	act, err := Decide(u.Current, m.Version, rb, a.Floor)
	if err != nil {
		return nil, err
	}
	a.Action = act
	if act == ActUpToDate && u.pairBroken(m.Version) {
		a.Action, a.Repair = ActUpdate, true // Apply reinstalls both programs
	}
	return a, nil
}

// pairBroken: on Windows, the two programs are not a complete install of version (an interrupted update or a rollback
// left the marker at something else, or, with Restore, the window-less program is missing).
func (u *Updater) pairBroken(version string) bool {
	if companionOf(u.fileName()) == "" {
		return false
	}
	e, err := u.exe()
	if err != nil {
		return false
	}
	return u.pairBrokenAt(e, version)
}

func (u *Updater) pairBrokenAt(exe, version string) bool {
	if companionOf(u.fileName()) == "" {
		return false
	}
	dir := filepath.Dir(exe)
	if pairMarkerDiffers(dir, version) {
		return true
	}
	if !u.Restore {
		return false // only the user puts back what an antivirus program may have removed
	}
	_, err := os.Stat(filepath.Join(dir, platform.GUIName))
	return errors.Is(err, os.ErrNotExist)
}

// Status compares the running version with a (verified) manifest.
type Status struct {
	Current     string `json:"current"`
	Latest      string `json:"latest"`
	Newer       bool   `json:"newer"` // latest > current
	Older       bool   `json:"older"` // latest < current (a downgrade)
	MinVersion  string `json:"min_version,omitempty"`
	Unsupported bool   `json:"unsupported"` // current < min_version
	PublishedAt string `json:"published_at,omitempty"`
}

func (u *Updater) Compare(m *Manifest) (*Status, error) {
	c, err := Compare(u.Current, m.Version)
	if err != nil {
		return nil, err
	}
	s := &Status{Current: u.Current, Latest: m.Version, Newer: c < 0, Older: c > 0, MinVersion: m.MinVersion, PublishedAt: m.PublishedAt}
	if m.MinVersion != "" {
		if mc, err := Compare(u.Current, m.MinVersion); err == nil && mc < 0 {
			s.Unsupported = true
		}
	}
	return s, nil
}

// Result of Apply.
type Result struct {
	From, To string
	Updated  bool
	Prev     string // path of the kept previous binary
	OnDisk   bool   // the installed binary already was the new version (an earlier `foxsync update`); nothing was downloaded
}

func (u *Updater) fileName() string {
	if u.File != "" {
		return u.File
	}
	return FileName()
}

func (u *Updater) exe() (string, error) {
	p := u.Exe
	if p == "" {
		var err error
		if p, err = os.Executable(); err != nil {
			return "", err
		}
	}
	// the window-less copy on Windows (foxsyncw.exe) is made from foxsync.exe: that is the file an update replaces
	p = platform.ConsoleExeFor(p)
	real, err := filepath.EvalSymlinks(p)
	if errors.Is(err, fs.ErrNotExist) {
		// foxsyncw.exe runs on after its partner was taken away (an antivirus program): the update puts the new one there
		dir, derr := filepath.EvalSymlinks(filepath.Dir(p))
		if derr != nil {
			return "", err
		}
		return filepath.Join(dir, filepath.Base(p)), nil
	}
	return real, err
}

// Apply installs the release described by the verified manifest m. It refuses a downgrade unless
// allowDowngrade, verifies size and sha256 of the download against the manifest, and replaces the
// binary atomically (rename within its directory). The previous binary stays as <exe>.prev.
func (u *Updater) Apply(ctx context.Context, m *Manifest, allowDowngrade bool) (*Result, error) {
	st, err := u.Compare(m)
	if err != nil {
		return nil, err
	}
	res := &Result{From: u.Current, To: m.Version}
	if st.Older && !allowDowngrade {
		return res, ErrDowngrade
	}
	if f := u.floor(); f != "" {
		if c, err := Compare(m.Version, f); err == nil && c < 0 {
			return res, fmt.Errorf("%w: %s is older than %s", ErrBelowFloor, m.Version, f)
		}
	}
	// a Windows pair that a rollback or a crash left half old counts as not current, so it is repaired from the manifest
	repair := u.pairBroken(m.Version)
	if !st.Newer && !st.Older && !repair {
		return res, nil // already current
	}
	if st.Newer && !repair {
		if e, err := u.exe(); err == nil && InstalledVersion(e) == m.Version {
			res.Updated, res.OnDisk = true, true
			return res, nil
		}
	}
	exe, err := u.exe()
	if err != nil {
		return res, err
	}
	unlock, err := platform.LockDir(filepath.Dir(exe))
	if err != nil {
		return res, err
	}
	defer unlock()
	removeLeftovers(filepath.Dir(exe))
	return res, u.place(ctx, m, exe, res)
}

// place downloads the release files of m and puts them in place as exe (and, on Windows, the window-less program beside
// it). Everything is checked before anything is replaced. exe need not exist yet.
func (u *Updater) place(ctx context.Context, m *Manifest, exe string, res *Result) error {
	name := u.fileName()
	if _, ok := m.Files[name]; !ok {
		return fmt.Errorf("%w (%s)", ErrNoFile, name)
	}
	cname := companionOf(name)
	if cname != "" {
		if _, ok := m.Files[cname]; !ok {
			return fmt.Errorf("%w (%s)", ErrNoFile, cname)
		}
	}
	dir := filepath.Dir(exe)
	// Everything is downloaded and verified (size, sha256, magic) before anything on disk is touched, so a failed
	// or interrupted download changes nothing.
	downloading := time.Now()
	tmpName, err := u.fetchFile(ctx, m, name, dir)
	if err != nil {
		u.observe("download", downloading, 0, err)
		return err
	}
	defer func() { _ = os.Remove(tmpName) }() // no-op after a successful rename
	if cname == "" {
		u.observe("download", downloading, m.Files[name].Size, nil)
		placing := time.Now()
		// u.raiseFloor runs before the new binary is in place: a crash in between must not lose the floor
		prev, err := swapIn(tmpName, exe, func() { u.raiseFloor(m.MinVersion) })
		u.observe("place", placing, 0, err)
		if err != nil {
			return err
		}
		res.Updated, res.Prev = true, prev
		return nil
	}
	// Windows: two programs from the same signed manifest. The window-less one is swapped first (it is what the logon
	// task starts), then the console one. If the second swap fails the first is put back, so a failure leaves the old
	// working pair; a crash between the two leaves a new window-less program next to an old console program, both
	// from signed releases, and the next update run sees foxsync.exe still old and repeats the whole update.
	ctmp, err := u.fetchFile(ctx, m, cname, dir)
	if err != nil {
		u.observe("download", downloading, 0, err)
		return err
	}
	defer func() { _ = os.Remove(ctmp) }()
	u.observe("download", downloading, m.Files[name].Size+m.Files[cname].Size, nil)
	placing := time.Now()
	err = u.placePair(m, exe, dir, tmpName, ctmp, res)
	u.observe("place", placing, 0, err)
	return err
}

// placePair puts the two Windows programs in place.
func (u *Updater) placePair(m *Manifest, exe, dir, tmpName, ctmp string, res *Result) error {
	cexe := filepath.Join(dir, platform.GUIName)
	writePairMarker(dir, "updating") // a crash from here on leaves a marker that makes the next run repair the pair
	cprev, err := swapIn(ctmp, cexe, func() { u.raiseFloor(m.MinVersion) })
	if err != nil {
		return err
	}
	prev, err := swapIn(tmpName, exe, func() {})
	if err != nil {
		if rerr := undoSwap(cprev, cexe, restorePrev); rerr != nil {
			return fmt.Errorf("%w (and the window-less program could not be put back: %v)", err, rerr)
		}
		return err
	}
	writePairMarker(dir, m.Version)
	cleanOld(dir)
	res.Prev = prev
	if u.pairBrokenAt(exe, m.Version) {
		// the marker could not be written or a program is gone again (antivirus): reporting "updated" would restart the
		// daemon into the same repair, forever; as an error it is retried at the next regular check
		return blocked{fmt.Errorf("both programs were installed, but the install of %s does not hold (%s or %s missing or not writable; antivirus software may have removed a program)", m.Version, pairMarkerName, platform.GUIName)}
	}
	res.Updated = true
	return nil
}

// blocked marks a failure that looks like something removed a program (diagnostics reports it as such).
type blocked struct{ error }

func (blocked) Blocked() bool   { return true }
func (b blocked) Unwrap() error { return b.error }

// fetchFile downloads release file name of manifest m into a temp file in dir and checks size, sha256 and magic
// against the signed manifest. It returns the temp file's name, or removes it and fails.
func (u *Updater) fetchFile(ctx context.Context, m *Manifest, name, dir string) (string, error) {
	fi := m.Files[name]
	tmp, err := os.CreateTemp(dir, ".foxsync-update-*")
	if err != nil {
		return "", fmt.Errorf("cannot write next to %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	fail := func(err error) (string, error) {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	base, err := api.ParseServer(u.Server)
	if err != nil {
		return fail(err)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", base.String()+"/agent/"+m.Version+"/"+name, nil)
	if err != nil {
		return fail(err)
	}
	resp, err := u.client().Do(req)
	if err != nil {
		return fail(fmt.Errorf("download: %w", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fail(fmt.Errorf("download: HTTP %d", resp.StatusCode))
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, fi.Size+1))
	if err != nil {
		return fail(fmt.Errorf("download: %w", err))
	}
	if n != fi.Size {
		return fail(fmt.Errorf("download size %d does not match the signed manifest (%d)", n, fi.Size))
	}
	if hex.EncodeToString(h.Sum(nil)) != fi.SHA256 {
		return fail(errors.New("download sha256 does not match the signed manifest"))
	}
	head := make([]byte, 4)
	if _, err := tmp.ReadAt(head, 0); err != nil || !magicOK(name, head) {
		if strings.HasSuffix(name, ".exe") {
			return fail(errors.New("download is not a Windows executable"))
		}
		return fail(errors.New("download is not an ELF executable"))
	}
	if err := tmp.Chmod(0o755); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return tmpName, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

// Rollback puts <exe>.prev back in place (atomic rename).
func (u *Updater) Rollback() (string, error) {
	exe, err := u.exe()
	if err != nil {
		return "", err
	}
	prev := exe + ".prev"
	if _, err := os.Stat(prev); err != nil {
		return "", errors.New("there is no previous version to roll back to")
	}
	dir := filepath.Dir(exe)
	gui := filepath.Join(dir, platform.GUIName)
	// an update that was interrupted leaves the two programs from different releases: finish or repair it first
	if pairMarkerIs(dir, "updating") {
		return "", errors.New("an update was interrupted and the two programs may be from different releases; run foxsync update first, then roll back")
	}
	// the kept binaries are an older release: never put back one below the floor (AS-7); the window-less program is
	// checked too (it answers `version` like the console one)
	toRestore := []string{prev}
	if _, err := os.Stat(gui + ".prev"); err == nil {
		toRestore = append(toRestore, gui+".prev")
	}
	if f := u.floor(); f != "" {
		for _, p := range toRestore {
			v := InstalledVersion(p)
			if v == "" {
				return "", fmt.Errorf("%w: %s does not report its version, so it cannot be checked against the floor %s", ErrBelowFloor, filepath.Base(p), f)
			}
			if c, err := Compare(v, f); err == nil && c < 0 {
				return "", fmt.Errorf("%w: %s is version %s, the oldest this computer accepts is %s", ErrBelowFloor, filepath.Base(p), v, f)
			}
		}
	}
	if err := restorePrev(prev, exe); err != nil {
		return "", err
	}
	// Windows: the window-less program goes back with it (only an update that installed both leaves this file)
	if _, err := os.Stat(gui); err == nil {
		writePairMarker(filepath.Dir(exe), "rolled back") // the next update run repairs the pair even at the same version
	}
	if _, err := os.Stat(gui + ".prev"); err == nil {
		if err := restorePrev(gui+".prev", gui); err != nil {
			return "", fmt.Errorf("the console program is back, the window-less one could not be restored: %w", err)
		}
	}
	return exe, nil
}

// InstalledVersion asks the binary at exe for its version ("foxsync <version> (...)"), "" if it cannot.
func InstalledVersion(exe string) string {
	v, _ := programVersion(exe, 5*time.Second)
	return v
}

// programVersion is InstalledVersion with its own patience; late says the program did not answer in that time.
func programVersion(exe string, within time.Duration) (version string, late bool) {
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "version")
	cmd.WaitDelay = time.Second
	platform.NoWindow(cmd) // the daemon has no console: no window flashing during an automatic update
	out, err := cmd.Output()
	if err != nil {
		return "", ctx.Err() != nil
	}
	f := strings.Fields(string(out))
	if len(f) >= 2 && f[0] == "foxsync" && versionRE.MatchString(f[1]) {
		return f[1], false
	}
	return "", false
}
