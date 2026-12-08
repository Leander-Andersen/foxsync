package release

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/api"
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
	req.Header.Set("user-agent", api.UserAgent())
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
	pub, err := u.key()
	if err != nil {
		return nil, err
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
		return nil, err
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
	a := &Assessment{Current: u.Current, Target: m.Version, Rollback: rb, Floor: u.floor(), MinVersion: m.MinVersion, PublishedAt: m.PublishedAt}
	act, err := Decide(u.Current, m.Version, rb, a.Floor)
	if err != nil {
		return nil, err
	}
	a.Action = act
	return a, nil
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

func (u *Updater) exe() (string, error) {
	p := u.Exe
	if p == "" {
		var err error
		if p, err = os.Executable(); err != nil {
			return "", err
		}
	}
	return filepath.EvalSymlinks(p)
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
	if !st.Newer && !st.Older {
		return res, nil // already current
	}
	if st.Newer {
		if e, err := u.exe(); err == nil && InstalledVersion(e) == m.Version {
			res.Updated, res.OnDisk = true, true
			return res, nil
		}
	}
	name := u.File
	if name == "" {
		name = FileName()
	}
	fi, ok := m.Files[name]
	if !ok {
		return res, fmt.Errorf("%w (%s)", ErrNoFile, name)
	}
	exe, err := u.exe()
	if err != nil {
		return res, err
	}
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".foxsync-update-*")
	if err != nil {
		return res, fmt.Errorf("cannot write next to %s: %w", exe, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op after a successful rename

	base, err := api.ParseServer(u.Server)
	if err != nil {
		_ = tmp.Close()
		return res, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", base.String()+"/agent/"+m.Version+"/"+name, nil)
	if err != nil {
		_ = tmp.Close()
		return res, err
	}
	resp, err := u.client().Do(req)
	if err != nil {
		_ = tmp.Close()
		return res, fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		_ = tmp.Close()
		return res, fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, fi.Size+1))
	if err != nil {
		_ = tmp.Close()
		return res, fmt.Errorf("download: %w", err)
	}
	if n != fi.Size {
		_ = tmp.Close()
		return res, fmt.Errorf("download size %d does not match the signed manifest (%d)", n, fi.Size)
	}
	if hex.EncodeToString(h.Sum(nil)) != fi.SHA256 {
		_ = tmp.Close()
		return res, errors.New("download sha256 does not match the signed manifest")
	}
	head := make([]byte, 4)
	if _, err := tmp.ReadAt(head, 0); err != nil || string(head) != "\x7fELF" {
		_ = tmp.Close()
		return res, errors.New("download is not an ELF executable")
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return res, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return res, err
	}
	if err := tmp.Close(); err != nil {
		return res, err
	}
	// keep the old binary: hard link (same inode, so the running process is unaffected), copy as fallback
	prev := exe + ".prev"
	_ = os.Remove(prev)
	if err := os.Link(exe, prev); err != nil {
		if cerr := copyFile(exe, prev); cerr != nil {
			return res, fmt.Errorf("cannot keep the previous binary: %w", cerr)
		}
	}
	u.raiseFloor(m.MinVersion) // before the new binary is in place: a crash in between must not lose the floor
	if err := os.Rename(tmpName, exe); err != nil {
		return res, fmt.Errorf("replace binary: %w", err)
	}
	res.Updated, res.Prev = true, prev
	return res, nil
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
	// the kept binary is an older release: never put back one below the floor (AS-7)
	if f := u.floor(); f != "" {
		v := InstalledVersion(prev)
		if v == "" {
			return "", fmt.Errorf("%w: the previous binary does not report its version, so it cannot be checked against the floor %s", ErrBelowFloor, f)
		}
		if c, err := Compare(v, f); err == nil && c < 0 {
			return "", fmt.Errorf("%w: the previous version is %s, the oldest this computer accepts is %s", ErrBelowFloor, v, f)
		}
	}
	if err := os.Rename(prev, exe); err != nil {
		return "", err
	}
	return exe, nil
}

// InstalledVersion asks the binary at exe for its version ("foxsync <version> (...)"), "" if it cannot.
func InstalledVersion(exe string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "version").Output()
	if err != nil {
		return ""
	}
	f := strings.Fields(string(out))
	if len(f) >= 2 && f[0] == "foxsync" && versionRE.MatchString(f[1]) {
		return f[1]
	}
	return ""
}
