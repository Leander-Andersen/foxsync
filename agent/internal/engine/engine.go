// Package engine orchestrates discovery, snapshot, encryption and the server API into the
// push / pull / restore / status operations.
package engine

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/discover"
	"foxsync/internal/extcompat"
	"foxsync/internal/fsutil"
	"foxsync/internal/policy"
	"foxsync/internal/release"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Conflict is handed to a Merger when a commit loses the compare-and-swap (HTTP 409).
type Conflict struct {
	ProfileID  string
	Layer      string
	Base       string // our base snapshot ("" = none)
	RemoteHead string // the server's current head
	Local      *snapshot.Manifest
	Refs       []snapshot.ChunkRef // where the local chunks can be read from
	// LostBase: Base was this device's last synced snapshot but the server no longer has it (retention removed it
	// while the browser stayed open). Base is "" then, and the merge runs like a first transfer: both sides are
	// kept, nothing is deleted.
	LostBase bool
	// BaseM, when set, is the merge base instead of the manifest of Base: the local manifest an earlier merge already
	// folded into the history (DESIGN section 55). Base stays the real snapshot id (merge_parent).
	BaseM *snapshot.Manifest
	// Committed is told the merged manifest once the server holds it (DESIGN section 68).
	Committed func(*snapshot.Manifest)
	// Listed are conflict entries the merged result carries besides its own (a held database, DESIGN section 77).
	Listed []snapshot.ConflictEntry
	// Committing, when set, is told the manifest blob of a merge right before it is committed (see pendingcommit.go).
	Committing func(manifestBlob string)
}

// Merger is the seam for a 3-way merge of (base, local, remote) that returns the id of the
// merged snapshot it committed (or the remote head when it already contains everything).
// Engines use ThreeWay; NoMerge reports the conflict instead.
type Merger interface {
	Resolve(ctx context.Context, e *Engine, c Conflict) (snapshotID string, err error)
}

// ErrConflict is returned by NoMerge: the remote head moved and nothing is merged or changed.
var ErrConflict = errors.New("remote head moved; merge required")

type NoMerge struct{}

func (NoMerge) Resolve(context.Context, *Engine, Conflict) (string, error) { return "", ErrConflict }

type Engine struct {
	plainContainers bool    // tests: behave like a version before container ids
	memRec          *[]byte // set while comparing: the record of the containers is kept here, not on disk
	St              *state.State
	Cfg             *state.Config
	API             *api.Client
	Keys            *crypt.Keys // keys of ONE profile; only set on the copy returned by scoped()
	ks              *keyState   // the account keyring as this device sees it
	Pol             *policy.Policy
	polSeen         time.Time // the stored rules AdoptNewerPolicy looked at last
	Merger          Merger
	Out             io.Writer
	Err             io.Writer
	now             func() time.Time // tests; nil: time.Now
	// readOnly is set on the engine NewReadOnly returns: nothing is written under the data folder or into a profile,
	// and staging goes to tmp. stageCtx ends a long staging early.
	readOnly bool
	tmp      string
	stageCtx context.Context
}

func (e *Engine) printf(f string, a ...any) { fmt.Fprintf(e.Out, f, a...) }
func (e *Engine) warnf(f string, a ...any)  { fmt.Fprintf(e.Err, "warning: "+f+"\n", a...) }

// Open builds an Engine from on-disk state. The device must be enrolled. The keyring is refreshed
// from the server (a server that cannot be reached leaves the local keyring in use); an account
// disabled by an administrator is returned as an error.
func Open(ctx context.Context, st *state.State, out, errw io.Writer) (*Engine, error) {
	cfg, err := st.LoadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Server == "" || cfg.DeviceID == "" {
		return nil, errors.New("this computer is not connected; run: foxsync enroll --server <origin>")
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return nil, err
	}
	e := &Engine{St: st, Cfg: cfg, API: api.New(base, st.RefreshStoreFor(cfg.Server)), ks: newKeyState(), Merger: NewThreeWay(), Out: out, Err: errw}
	if err := e.loadLocalKeys(); err != nil {
		return nil, err
	}
	// approved anew and not compared yet: nothing runs before the account is known to be the right one
	if cfg.AccountCheck {
		if err := e.checkAccountNow(ctx); err != nil {
			return nil, err
		}
	}
	if _, err := e.RefreshKeys(ctx); err != nil && api.IsAccountDisabled(err) {
		return nil, err
	}
	e.ReconcileDeleted(ctx) // synced profiles deleted on the server: unlink them here, keep the local profile, note it
	e.Pol = e.loadPolicy(ctx)
	return e, nil
}

// policyKey is the key server policies must be signed with (the release key compiled into this build; tests swap it).
var policyKey = release.EmbeddedKey

// loadPolicy: server copy -> last good cached copy -> embedded default. A server copy counts only with a valid release
// key signature over its exact bytes and a version not below the trusted one (AS-13); otherwise the cached signed copy
// stays, else the embedded one, and the reason is logged once.
func (e *Engine) loadPolicy(ctx context.Context) *policy.Policy {
	var pub ed25519.PublicKey
	if k, err := policyKey(); err == nil {
		pub = k
	}
	sigPath := e.St.PolicyCache() + ".sig"
	trusted := embeddedVersion()
	cached := cachedSigned(e.St, pub)
	if cached != nil && cached.Version > trusted {
		trusted = cached.Version
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if b, sig, err := e.API.PolicySigned(cctx); err == nil {
		p, verr := policy.VerifySigned(pub, b, sig, trusted)
		if verr == nil {
			_ = fsutil.MkdirPrivate(e.St.Env.DataDir)
			_ = fsutil.WriteFileAtomic(e.St.PolicyCache(), b, 0o600)
			_ = fsutil.WriteFileAtomic(sigPath, []byte(strings.TrimSpace(sig)+"\n"), 0o600)
			e.policyRejected("")
			return p
		}
		e.policyRejected(verr.Error())
	}
	// an older cached copy never beats the policy built into this (newer) binary
	if cached != nil && cached.Version >= embeddedVersion() {
		return cached
	}
	return policy.Embedded()
}

// RefreshPolicy asks the server for the rules now. A sync the owner asked for does this first, so it never runs on rules
// that are up to an hour old.
func (e *Engine) RefreshPolicy(ctx context.Context) { e.Pol = e.loadPolicy(ctx) }

// AdoptNewerPolicy takes over newer signed rules that another foxsync program on this computer fetched (every
// command-line run does), without a network request. It reports whether the rules changed.
func (e *Engine) AdoptNewerPolicy() bool {
	fi, err := os.Stat(e.St.PolicyCache() + ".sig") // written after the rules themselves
	if err != nil || fi.ModTime().Equal(e.polSeen) {
		return false
	}
	p := TrustedPolicy(e.St)
	if p.Version <= e.Pol.Version {
		if p.Version == e.Pol.Version {
			e.polSeen = fi.ModTime()
		}
		return false
	}
	e.Pol, e.polSeen = p, fi.ModTime()
	return true
}

// embeddedVersion is the version of the policy compiled into this build (tests swap it).
var embeddedVersion = func() int { return policy.Embedded().Version }

// cachedSigned is the last server policy that was accepted (policy.json with its signature), re-verified; nil if none.
func cachedSigned(st *state.State, pub ed25519.PublicKey) *policy.Policy {
	b, err := os.ReadFile(st.PolicyCache())
	if err != nil {
		return nil
	}
	sb, err := os.ReadFile(st.PolicyCache() + ".sig")
	if err != nil {
		return nil
	}
	p, err := policy.VerifySigned(pub, b, string(sb), 0)
	if err != nil {
		return nil
	}
	return p
}

// TrustedPolicy is the policy this computer would use without asking the server: the cached signed one (not older than
// the built-in one), else the built-in one. For status lines that must not trust an unsigned cache.
func TrustedPolicy(st *state.State) *policy.Policy {
	var pub ed25519.PublicKey
	if k, err := policyKey(); err == nil {
		pub = k
	}
	if p := cachedSigned(st, pub); p != nil && p.Version >= embeddedVersion() {
		return p
	}
	return policy.Embedded()
}

// policyRejected warns once per distinct reason that the server's policy was not used ("" clears the memory).
func (e *Engine) policyRejected(reason string) {
	f := e.St.PolicyCache() + ".rejected"
	if reason == "" {
		_ = os.Remove(f)
		return
	}
	if b, err := os.ReadFile(f); err == nil && string(b) == reason {
		return
	}
	_ = fsutil.MkdirPrivate(e.St.Env.DataDir)
	_ = fsutil.WriteFileAtomic(f, []byte(reason), 0o600)
	e.warnf("the server's policy was not used (%s); keeping the last good signed policy, else the built-in one", reason)
}

// Layers of a mapping: the shared common layer, the browser family's native layer and, for a browser that shares
// settings of its own name with others, the mapped layer (DESIGN section 119).
func layersOf(m state.Mapping) []layerSpec {
	// The shared layers go first: what they take from the browser is judged against the own layer as last synced,
	// which the push of that layer moves on.
	l := []layerSpec{{"common", policy.Common}}
	if policy.HasMapped(m.Family) {
		l = append(l, layerSpec{policy.Mapped, policy.Mapped})
	}
	return append(l, layerSpec{m.Family, policy.Native})
}

type layerSpec struct{ Name, Target string }

// ---- selecting profiles ----

// LocalProfiles discovers profiles using the configured extra roots.
func (e *Engine) LocalProfiles() ([]discover.Profile, error) {
	return discover.Discover(e.St.Env.Home, e.Cfg.ExtraRoots)
}

// ResolveLocal finds one discovered profile by absolute path, "family:name", name or dir name.
func ResolveLocal(ps []discover.Profile, sel string) (*discover.Profile, error) {
	var hits []discover.Profile
	for _, p := range ps {
		if p.Path == sel || p.Family+":"+p.Name == sel || p.Name == sel || filepath.Base(p.Path) == sel {
			hits = append(hits, p)
		}
	}
	if len(hits) == 0 { // then ignore case: "user" finds "User"
		for _, p := range ps {
			if strings.EqualFold(p.Family+":"+p.Name, sel) || strings.EqualFold(p.Name, sel) || strings.EqualFold(filepath.Base(p.Path), sel) {
				hits = append(hits, p)
			}
		}
	}
	switch len(hits) {
	case 0:
		return nil, fmt.Errorf("no local profile matches %q (see: foxsync profiles)", sel)
	case 1:
		return &hits[0], nil
	}
	var names []string
	for _, h := range hits {
		names = append(names, h.Path)
	}
	return nil, fmt.Errorf("%q is ambiguous (%s); use the full path", sel, strings.Join(names, ", "))
}

// Mappings returns the linked profiles matching sel (all of them when sel is empty).
func (e *Engine) Mappings(sel string) ([]state.Mapping, error) {
	if sel == "" {
		if len(e.Cfg.Mappings) == 0 {
			return nil, errors.New("no profiles are synced yet; run: foxsync link <profile> --new <name>")
		}
		return e.Cfg.Mappings, nil
	}
	// The name (or id) of a synced profile selects every copy of it linked here, Firefox and Waterfox alike.
	var byLogical []state.Mapping
	for _, m := range e.Cfg.Mappings {
		if m.LogicalID == sel || m.LogicalName == sel {
			byLogical = append(byLogical, m)
		}
	}
	if len(byLogical) == 0 {
		for _, m := range e.Cfg.Mappings {
			if strings.EqualFold(m.LogicalName, sel) {
				byLogical = append(byLogical, m)
			}
		}
	}
	if len(byLogical) > 0 {
		return byLogical, nil
	}
	ps, err := e.LocalProfiles()
	if err != nil {
		return nil, err
	}
	p, err := ResolveLocal(ps, sel)
	if err != nil {
		return nil, err
	}
	m := e.Cfg.Mapping(p.Path)
	if m == nil {
		return nil, fmt.Errorf("profile %q is not synced; run: foxsync link %s --new <name>", sel, sel)
	}
	return []state.Mapping{*m}, nil
}

// ---- blobs and manifests ----

func (e *Engine) cachePath(id string) string { return filepath.Join(e.St.BlobCacheDir(), id) }

// blob returns verified plaintext for a blob id, using the local (encrypted) cache.
func (e *Engine) blob(ctx context.Context, id string) ([]byte, error) {
	if e.Keys == nil {
		return nil, errors.New("internal error: no profile key in scope")
	}
	return e.blobWith(ctx, id, e.Keys.OpenBlob)
}

// opened holds the cache files this process has seen whole. The cache is not flushed, so one from before a power cut can
// have a good start and no end, and only opening it shows that.
var opened sync.Map

// blobWith is blob with the way to open it.
func (e *Engine) blobWith(ctx context.Context, id string, open func(id string, ct []byte) ([]byte, error)) ([]byte, error) {
	if e.Keys == nil {
		return nil, errors.New("internal error: no profile key in scope")
	}
	if !api.ValidBlobID(id) {
		return nil, errors.New("invalid blob id")
	}
	if ct, err := os.ReadFile(e.cachePath(id)); err == nil {
		if pt, err := open(id, ct); err == nil {
			if !e.readOnly {
				opened.Store(e.cachePath(id), true)
				e.touchCache(id)
			}
			return pt, nil
		}
		if !e.readOnly {
			_ = os.Remove(e.cachePath(id)) // corrupt cache entry
		}
	}
	ct, err := e.API.GetBlob(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("download blob %s: %w", id[:8], err)
	}
	pt, err := open(id, ct)
	if err != nil {
		return nil, &unreadableError{fmt.Errorf("blob %s: %w", id[:8], err)}
	}
	if e.readOnly {
		return pt, nil
	}
	if err := fsutil.MkdirPrivate(e.St.BlobCacheDir()); err == nil {
		if fsutil.WriteFileCache(e.cachePath(id), ct, 0o600) == nil {
			opened.Store(e.cachePath(id), true)
		}
	}
	return pt, nil
}

// fetchLayer downloads (and verifies) the manifest and every chunk of a snapshot into the cache.
// head says the snapshot is being taken as the layer's current head (see LoadHeadManifest).
func (e *Engine) fetchLayer(ctx context.Context, lid, layer, sid string, head bool) (*snapshot.Manifest, int, error) {
	load := e.LoadManifest
	if head {
		load = e.LoadHeadManifest
	}
	_, _, m, err := load(ctx, lid, layer, sid)
	if err != nil {
		return nil, 0, err
	}
	var todo, unseen []string
	seen := map[string]bool{}
	for _, id := range m.Blobs() {
		if seen[id] {
			continue
		}
		seen[id] = true
		if e.cached(id) {
			e.touchCache(id)
			if _, ok := opened.Load(e.cachePath(id)); !ok {
				unseen = append(unseen, id)
			}
			continue
		}
		todo = append(todo, id)
	}
	if err := e.fetchBlobs(ctx, todo); err != nil {
		return nil, 0, err
	}
	// a damaged one is fetched again here, before a restore has written anything
	if err := snapshot.EachBlob(unseen, func(id string) ([]byte, error) { return e.blob(ctx, id) }, func([]byte) error { return nil }); err != nil {
		return nil, 0, err
	}
	return m, len(todo), nil
}

// cached says whether the cache holds the chunk. A file a power cut left empty or full of zeros does not count: the
// cache is written without waiting for the disk.
func (e *Engine) cached(id string) bool {
	f, err := os.Open(e.cachePath(id))
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, len(crypt.SealedPrefix))
	_, err = io.ReadFull(f, b)
	return err == nil && string(b) == crypt.SealedPrefix
}

// prefetch downloads what the cache lacks of ids, several at a time, for a caller that then reads them one by one. A
// failure is not reported: the caller meets it at the chunk that is missing.
func (e *Engine) prefetch(ctx context.Context, ids []string) {
	if e.readOnly || e.Keys == nil {
		return // nothing is cached there
	}
	var todo []string
	seen := map[string]bool{}
	for _, id := range ids {
		if !seen[id] && api.ValidBlobID(id) && !e.cached(id) {
			todo = append(todo, id)
		}
		seen[id] = true
	}
	if len(todo) > 1 {
		_ = e.fetchBlobs(ctx, todo)
	}
}

// writeEntry writes the content of a manifest entry to w.
func (e *Engine) writeEntry(ctx context.Context, f snapshot.FileEntry, w io.Writer) error {
	e.prefetch(ctx, f.Chunks)
	return snapshot.EachBlob(f.Chunks, func(id string) ([]byte, error) { return e.blob(ctx, id) }, func(b []byte) error {
		_, err := w.Write(b)
		return err
	})
}

// writeBase is writeEntry for an entry that is about to be compared with the staged file f: what both have in common is
// read from f. A changed database differs from its base in a few chunks, and a computer that sent the base itself has
// none of it in the cache, so every change used to download the whole database first (DESIGN section 79).
func (e *Engine) writeBase(ctx context.Context, f *snapshot.StagedFile, base snapshot.FileEntry, w io.Writer) error {
	here := map[string]snapshot.ChunkRef{}
	if f != nil && f.StagePath != "" && len(f.Lens) == len(f.Chunks) {
		var off int64
		for i, id := range f.Chunks {
			here[id] = snapshot.ChunkRef{ID: id, Path: f.StagePath, Off: off, Len: f.Lens[i]}
			off += int64(f.Lens[i])
		}
	}
	var far []string
	for _, id := range base.Chunks {
		if _, ok := here[id]; !ok {
			far = append(far, id)
		}
	}
	e.prefetch(ctx, far)
	return snapshot.EachBlob(base.Chunks, func(id string) ([]byte, error) {
		if r, ok := here[id]; ok {
			if b, err := r.Read(); err == nil && e.Keys.BlobID(b) == id {
				return b, nil
			}
		}
		return e.blob(ctx, id)
	}, func(b []byte) error {
		_, err := w.Write(b)
		return err
	})
}

// touchCache marks a cached blob as used now (at most once a day per blob), so pruneCache's age
// limit evicts what nothing has needed for a month, not what is in daily use (PF-13).
func (e *Engine) touchCache(id string) {
	p := e.cachePath(id)
	if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > 24*time.Hour {
		now := time.Now()
		_ = os.Chtimes(p, now, now)
	}
}

// cacheBlob stores a blob ciphertext this device just produced (a pushed manifest), so the next
// round does not download what it uploaded itself.
func (e *Engine) cacheBlob(id string, ct []byte) {
	if err := fsutil.MkdirPrivate(e.St.BlobCacheDir()); err == nil {
		_ = fsutil.WriteFileCache(e.cachePath(id), ct, 0o600)
	}
}

func (e *Engine) pruneCache(maxAge time.Duration) {
	ents, err := os.ReadDir(e.St.BlobCacheDir())
	if err != nil {
		return
	}
	for _, de := range ents {
		if fi, err := de.Info(); err == nil && time.Since(fi.ModTime()) > maxAge && api.ValidBlobID(de.Name()) {
			_ = os.Remove(filepath.Join(e.St.BlobCacheDir(), de.Name()))
		}
	}
}

// PlatformVersions returns the Gecko platform version known for each browser family, refreshed
// from the compatibility.ini of the profiles on this machine and remembered in the config (a
// family whose browser is not installed here keeps the last version seen).
func (e *Engine) PlatformVersions() map[string]string {
	out := map[string]string{}
	for k, v := range e.Cfg.PlatformVersions {
		out[k] = v
	}
	ps, _ := e.LocalProfiles()
	changed := false
	for _, p := range ps {
		if !p.Exists {
			continue
		}
		if v := extcompat.PlatformVersion(p.Path); v != "" {
			if n := extcompat.Newer(out[p.Family], v); n != out[p.Family] {
				out[p.Family] = n
				changed = true
			}
		}
	}
	if changed && !e.readOnly {
		_ = e.updateCfg(func(c *state.Config) error { c.PlatformVersions = out; return nil })
	}
	return out
}
