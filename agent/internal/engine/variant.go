package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/launch"
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// LogicalMappings returns the local mappings of a logical profile selected by name, id or the path
// / name of one of its local profiles.
func (e *Engine) LogicalMappings(sel string) ([]state.Mapping, error) {
	var out []state.Mapping
	for _, m := range e.Cfg.Mappings {
		if m.LogicalName == sel || m.LogicalID == sel {
			out = append(out, m)
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	ms, err := e.Mappings(sel)
	if err != nil {
		return nil, fmt.Errorf("no linked profile matches %q", sel)
	}
	for _, m := range e.Cfg.Mappings {
		if m.LogicalID == ms[0].LogicalID {
			out = append(out, m)
		}
	}
	return out, nil
}

// remoteProfile finds a synced profile of the account by id or (unique) name on the server.
func (e *Engine) remoteProfile(ctx context.Context, sel string) (*api.Profile, error) {
	ps, err := e.API.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	var hits []api.Profile
	for _, p := range ps {
		if p.ID == sel || p.Name == sel {
			hits = append(hits, p)
		}
	}
	if len(hits) == 0 {
		for _, p := range ps {
			if strings.EqualFold(p.Name, sel) {
				hits = append(hits, p)
			}
		}
	}
	switch len(hits) {
	case 0:
		return nil, fmt.Errorf("no synced profile matches %q", sel)
	case 1:
		return &hits[0], nil
	}
	return nil, fmt.Errorf("%d synced profiles are called %q; use the profile id", len(hits), sel)
}

func sandboxed(p string) bool {
	return strings.Contains(p, "/.var/app/") || strings.Contains(p, "/snap/")
}

// PickRoot chooses the profile root of a family for a new profile: the root where that browser
// already has a profiles.ini, native before Flatpak/Snap unless only one exists, and among several
// native ones the one whose profiles.ini changed last. An explicit override wins.
func (e *Engine) PickRoot(family, override string) (string, error) {
	if override != "" {
		abs, err := filepath.Abs(override)
		if err != nil {
			return "", err
		}
		return abs, nil
	}
	type cand struct {
		path string
		mt   int64
		sb   bool
	}
	var cs []cand
	for _, r := range discover.DefaultRoots(e.St.Env.Home, e.Cfg.ExtraRoots) {
		if r.Family != family {
			continue
		}
		fi, err := os.Stat(filepath.Join(r.Path, "profiles.ini"))
		if err != nil {
			continue
		}
		cs = append(cs, cand{r.Path, fi.ModTime().UnixNano(), sandboxed(r.Path)})
	}
	if len(cs) == 0 {
		return "", fmt.Errorf("no %s profile root with a profiles.ini was found; start %s once, or pass --root <dir>", family, family)
	}
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].sb != cs[j].sb {
			return !cs[i].sb
		}
		return cs[i].mt > cs[j].mt
	})
	return cs[0].path, nil
}

var unsafeDir = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func randDirPrefix() string {
	const alpha = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alpha[int(b[i])%len(alpha)]
	}
	return string(b)
}

type VariantResult struct {
	Mapping  state.Mapping
	Created  bool
	Root     string
	Restore  *RestoreResult
	Warnings []string
	SignIn   []string // add-ons that start without data here (DESIGN section 61); also part of Warnings
}

// CreateVariant creates the <family> variant of a logical profile on this machine (DESIGN section 3,
// "Linked duplicate"): a new profile directory in the family's root, registered in profiles.ini,
// filled from the common layer (and the family's native layer if it already exists on the server),
// with an otherwise empty native layer, and linked. If the variant already exists it is returned.
func (e *Engine) CreateVariant(ctx context.Context, sel, family, rootOverride string) (*VariantResult, error) {
	if discover.FamilyOf(family) == "" {
		return nil, errors.New("--family must be firefox, waterfox, chromium, chrome, brave, vivaldi or edge")
	}
	maps, err := e.LogicalMappings(sel)
	if err != nil || len(maps) == 0 {
		// Nothing of this synced profile is linked on this computer yet (a new computer): take it from the
		// server's list, so "Add to <browser>" works on any computer of the account.
		rp, rerr := e.remoteProfile(ctx, sel)
		if rerr != nil {
			if err != nil {
				return nil, err
			}
			return nil, rerr
		}
		maps = []state.Mapping{{LogicalID: rp.ID, LogicalName: rp.Name}}
	}
	for _, m := range maps {
		if m.Family == family {
			return &VariantResult{Mapping: m}, nil
		}
	}
	if discover.IsChromium(family) {
		return e.createChromiumVariant(ctx, maps, family, rootOverride)
	}
	if err := e.checkSameFamily(ctx, maps[0].LogicalID, family); err != nil {
		return nil, err
	}
	src := maps[0]
	seedFrom := src.Family
	if seedFrom == "" {
		seedFrom = family // its own layer when the server has one, else the other browser's
	}
	root, err := e.PickRoot(family, rootOverride)
	if err != nil {
		return nil, err
	}
	dir, err := e.newProfileDir(root, family, src.LogicalName)
	if err != nil {
		return nil, err
	}
	res := &VariantResult{Created: true, Root: root}
	res.Warnings = withRunningNote(res.Warnings, root, family)
	m := state.Mapping{Path: filepath.Clean(dir), Family: family, LogicalID: src.LogicalID, LogicalName: src.LogicalName}
	if err := e.fillVariant(ctx, m, seedFrom, res); err != nil {
		return res, err
	}
	return res, nil
}

// fillVariant is the shared tail of CreateVariant and of joining an empty local profile to a synced
// profile: seed a Places database from the native layer of seedFrom (when given), register the mapping,
// then restore common + the family's native layer (when it exists) into m.Path, with the usual backup.
// res.Mapping and res.Restore are filled in.
func (e *Engine) fillVariant(ctx context.Context, m state.Mapping, seedFrom string, res *VariantResult) error {
	// A Places database with the right schema but no data, derived from the other variant's
	// native layer, so the bookmarks of the common layer can be applied before the first start.
	if err := discover.SetStoreID(filepath.Dir(m.Path), m.Path, true); err != nil {
		res.Warnings = append(res.Warnings, "toolkit.profiles.storeID not written ("+err.Error()+")")
	}
	if seedFrom != "" {
		if err := e.seedPlacesAny(ctx, m.LogicalID, seedFrom, m.Path); err != nil {
			res.Warnings = append(res.Warnings, "places.sqlite not seeded ("+err.Error()+"); the bookmarks are added by foxsync after the browser has started once")
		}
	}
	if err := e.updateCfg(func(c *state.Config) error { c.SetMapping(m); return nil }); err != nil {
		return err
	}
	res.Mapping = m
	rr, err := e.RestoreProfile(ctx, m, RestoreOpts{})
	if err != nil {
		return fmt.Errorf("variant registered at %s, but filling it failed: %w", m.Path, err)
	}
	res.Restore = rr
	res.Warnings = append(res.Warnings, rr.Apply.Warnings...)
	res.SignIn = snapshot.SignInNotices(m.Path)
	res.Warnings = append(res.Warnings, res.SignIn...)
	return nil
}

type JoinResult struct {
	Variant  *VariantResult
	HadLayer bool // the synced profile already had this browser's own layer
}

// JoinEmpty fills an existing, never-used local profile from the synced profile m points to and links it.
// If the synced profile already has this family's native layer, common + that layer are restored;
// otherwise the profile is filled from common with an empty native layer (what CreateVariant does for a
// new directory). Refused while the browser has the profile open; on failure no link is left behind.
func (e *Engine) JoinEmpty(ctx context.Context, m state.Mapping) (*JoinResult, error) {
	if in, why := inUse(m.Path); in {
		return nil, &ErrInUse{Why: why}
	}
	if isChromium(m) {
		vr := &VariantResult{}
		jr := &JoinResult{Variant: vr}
		if err := e.fillChromium(ctx, m, vr); err != nil {
			if vr.Restore == nil {
				e.dropMapping(m.Path)
			}
			return jr, err
		}
		return jr, nil
	}
	own, err := e.API.Head(ctx, m.LogicalID, m.Family)
	if err != nil {
		return nil, err
	}
	other := discover.Firefox
	if m.Family == discover.Firefox {
		other = discover.Waterfox
	}
	jr := &JoinResult{HadLayer: own != ""}
	seedFrom := ""
	if own == "" {
		seedFrom = other
	}
	vr := &VariantResult{}
	jr.Variant = vr
	if err := e.fillVariant(ctx, m, seedFrom, vr); err != nil {
		if vr.Restore == nil {
			e.dropMapping(m.Path) // nothing was applied: the directory is still the user's empty profile
		}
		return jr, err
	}
	return jr, nil
}

func (e *Engine) dropMapping(path string) {
	var dropped []state.Mapping
	if e.updateCfg(func(c *state.Config) error {
		dropped = dropMappingsWhere(c, func(x state.Mapping) bool { return x.Path == path })
		return nil
	}) == nil {
		e.forgetMappingState(dropped)
	}
}

// seedPlacesAny seeds dir's places.sqlite from the first family's native layer that can provide one: first, then the
// other browser family.
func (e *Engine) seedPlacesAny(ctx context.Context, lid, first, dir string) error {
	other := discover.Firefox
	if first == discover.Firefox {
		other = discover.Waterfox
	}
	err1 := e.seedPlacesFromLayer(ctx, lid, first, dir)
	if err1 == nil {
		return nil
	}
	if err2 := e.seedPlacesFromLayer(ctx, lid, other, dir); err2 == nil {
		return nil
	}
	return err1
}

func (e *Engine) seedPlaces(ctx context.Context, src state.Mapping, family, dir string) error {
	return e.seedPlacesFromLayer(ctx, src.LogicalID, src.Family, dir)
}

// seedPlacesFromLayer writes an empty Places database with the schema of the given native layer's
// places.sqlite into dir, so bookmarks can be applied before the browser ran once.
func (e *Engine) seedPlacesFromLayer(ctx context.Context, lid, other, dir string) error {
	e, kerr := e.scoped(ctx, lid)
	if kerr != nil {
		return kerr
	}
	head, err := e.API.Head(ctx, lid, other)
	if err != nil {
		return err
	}
	if head == "" {
		return errors.New("the " + other + " layer has no snapshot yet; run foxsync push on that profile first")
	}
	_, _, man, err := e.LoadHeadManifest(ctx, lid, other, head)
	if err != nil {
		return err
	}
	f, ok := man.Files["places.sqlite"]
	if !ok {
		return errors.New("no places.sqlite in the " + other + " layer")
	}
	if err := e.St.MkdirData(e.St.TmpDir()); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(e.St.TmpDir(), "seed-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	raw := filepath.Join(tmp, "src.sqlite")
	out, err := os.OpenFile(raw, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	for _, c := range f.Chunks {
		b, err := e.blob(ctx, c)
		if err != nil {
			out.Close()
			return err
		}
		if _, err := out.Write(b); err != nil {
			out.Close()
			return err
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	seeded := filepath.Join(tmp, "seed.sqlite")
	if err := places.SeedEmpty(raw, seeded); err != nil {
		return err
	}
	return fsutil.CopyFileAtomic(seeded, filepath.Join(dir, "places.sqlite"), 0o600)
}

type OpenOpts struct {
	Family string
	Extra  []string // extra browser arguments (e.g. --headless)
	DryRun bool
}

type OpenResult struct {
	Mapping  state.Mapping
	Created  *VariantResult
	Command  []string
	PID      int
	InUse    bool
	SyncNote string
}

// OpenProfile opens a logical profile in a browser family, creating the variant if needed, applying
// pending remote changes first (the browser is not running yet), then starting the browser.
func (e *Engine) OpenProfile(ctx context.Context, sel string, o OpenOpts) (*OpenResult, error) {
	maps, _ := e.LogicalMappings(sel) // nothing linked here yet: CreateVariant takes it from the server
	res := &OpenResult{}
	var m *state.Mapping
	for i := range maps {
		if maps[i].Family == o.Family {
			m = &maps[i]
		}
	}
	if m == nil {
		vr, err := e.CreateVariant(ctx, sel, o.Family, "")
		if err != nil {
			return nil, err
		}
		res.Created = vr
		m = &vr.Mapping
	}
	res.Mapping = *m
	br, err := launch.Find(o.Family, e.Cfg.Browsers)
	if err != nil {
		return res, err
	}
	if in, _ := inUse(m.Path); in {
		res.InUse = true
		return res, nil // already open in this profile: nothing to start
	}
	if res.Created == nil {
		so := e.SyncProfile(ctx, *m)
		switch {
		case so.Err != nil:
			res.SyncNote = "sync before opening failed: " + so.Err.Error()
		case so.Conflict != nil:
			res.SyncNote = "sync before opening hit a conflict; opening the local state"
		}
	}
	pname := m.LogicalName
	if ps, err := e.LocalProfiles(); err == nil {
		for _, p := range ps {
			if p.Path == m.Path && p.Name != "" {
				pname = p.Name
			}
		}
	}
	res.Command = br.Command(m.Path, pname, o.Extra).Args
	if o.DryRun {
		return res, nil
	}
	c, err := br.Start(m.Path, pname, o.Extra)
	if err != nil {
		return res, err
	}
	res.PID = c.Process.Pid
	return res, nil
}
