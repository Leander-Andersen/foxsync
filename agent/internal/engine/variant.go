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

	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/launch"
	"foxsync/internal/places"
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
}

// CreateVariant creates the <family> variant of a logical profile on this machine (DESIGN section 3,
// "Linked duplicate"): a new profile directory in the family's root, registered in profiles.ini,
// filled from the common layer (and the family's native layer if it already exists on the server),
// with an otherwise empty native layer, and linked. If the variant already exists it is returned.
func (e *Engine) CreateVariant(ctx context.Context, sel, family, rootOverride string) (*VariantResult, error) {
	if family != discover.Firefox && family != discover.Waterfox {
		return nil, errors.New("--family must be firefox or waterfox")
	}
	maps, err := e.LogicalMappings(sel)
	if err != nil {
		return nil, err
	}
	for _, m := range maps {
		if m.Family == family {
			return &VariantResult{Mapping: m}, nil
		}
	}
	src := maps[0]
	root, err := e.PickRoot(family, rootOverride)
	if err != nil {
		return nil, err
	}
	if p, busy := discover.RootInUse(root); busy {
		return nil, fmt.Errorf("the profile %s in %s is in use; close that browser, then try again", filepath.Base(p), root)
	}
	name := src.LogicalName
	dirName := randDirPrefix() + "." + strings.Trim(unsafeDir.ReplaceAllString(name, "-"), "-.")
	if len(dirName) > 60 {
		dirName = dirName[:60]
	}
	dir := filepath.Join(root, dirName)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	if _, err := discover.RegisterProfile(root, name, dirName); err != nil {
		_ = os.Remove(dir) // empty, ours
		return nil, err
	}
	res := &VariantResult{Created: true, Root: root}
	// A Places database with the right schema but no data, derived from the other variant's
	// native layer, so the bookmarks of the common layer can be applied before the first start.
	if err := e.seedPlaces(ctx, src, family, dir); err != nil {
		res.Warnings = append(res.Warnings, "places.sqlite not seeded ("+err.Error()+"); bookmarks arrive after the browser ran once and `foxsync restore` is repeated")
	}
	m := state.Mapping{Path: filepath.Clean(dir), Family: family, LogicalID: src.LogicalID, LogicalName: src.LogicalName}
	e.Cfg.SetMapping(m)
	if err := e.St.SaveConfig(e.Cfg); err != nil {
		return nil, err
	}
	res.Mapping = m
	rr, err := e.RestoreProfile(ctx, m, RestoreOpts{})
	if err != nil {
		return res, fmt.Errorf("variant registered at %s, but filling it failed: %w", dir, err)
	}
	res.Restore = rr
	res.Warnings = append(res.Warnings, rr.Apply.Warnings...)
	return res, nil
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
	_, _, man, err := e.LoadManifest(ctx, head)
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
	maps, err := e.LogicalMappings(sel)
	if err != nil {
		return nil, err
	}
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
