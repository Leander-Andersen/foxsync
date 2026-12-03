package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/state"
)

// Local profile management (DESIGN section 20): create an empty browser profile, copy a synced profile into a
// new unlinked one, delete a local profile (to the trash, never removed). All of them work only inside the
// browsers' own profile roots (discover.DefaultRoots plus the configured extra roots) and register profiles in
// the classic profiles.ini; the "Profile Groups" sqlite store of Waterfox 6 / Firefox 138+ is never written.

// KnownRoot returns root when it is one of the family's profile roots on this machine ("" = the default pick).
func (e *Engine) KnownRoot(family, root string) (string, error) {
	if family != discover.Firefox && family != discover.Waterfox {
		return "", errors.New("the browser must be firefox or waterfox")
	}
	if root == "" {
		return e.PickRoot(family, "")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	for _, r := range discover.DefaultRoots(e.St.Env.Home, e.Cfg.ExtraRoots) {
		if r.Family == family && filepath.Clean(r.Path) == filepath.Clean(abs) {
			return filepath.Clean(abs), nil
		}
	}
	return "", fmt.Errorf("%s is not a %s profile folder foxsync knows (see: foxsync profiles); new profiles are only created inside a browser's own profile folder", root, family)
}

// ProfileRoots lists, for the GUI, the roots a new profile of the family can go to.
func (e *Engine) ProfileRoots(family string) []string {
	var out []string
	for _, r := range discover.DefaultRoots(e.St.Env.Home, e.Cfg.ExtraRoots) {
		if r.Family != family {
			continue
		}
		if _, err := os.Stat(filepath.Join(r.Path, "profiles.ini")); err == nil {
			out = append(out, r.Path)
		}
	}
	return out
}

func validProfileName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 || strings.ContainsAny(name, "\r\n\x00") {
		return "", errors.New("give the profile a name (1-100 characters, one line)")
	}
	return name, nil
}

// newProfileDir creates a profile folder in root and registers it in profiles.ini (refused while a browser
// runs in that root, or when the name is taken).
func (e *Engine) newProfileDir(root, name string) (dir string, err error) {
	if p, busy := discover.RootInUse(root); busy {
		return "", fmt.Errorf("the profile %s in %s is in use; close that browser, then try again", filepath.Base(p), root)
	}
	dirName := randDirPrefix() + "." + strings.Trim(unsafeDir.ReplaceAllString(name, "-"), "-.")
	if len(dirName) > 60 {
		dirName = dirName[:60]
	}
	dir = filepath.Join(root, dirName)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	if _, err := discover.RegisterProfile(root, name, dirName); err != nil {
		_ = os.Remove(dir) // empty, ours
		return "", err
	}
	return filepath.Clean(dir), nil
}

type NewProfileResult struct {
	Family   string
	Name     string
	Path     string
	Root     string
	Warnings []string
}

// CreateEmptyProfile makes a new, empty profile for the browser family and registers it in profiles.ini.
// The browser fills it on its first start.
func (e *Engine) CreateEmptyProfile(family, name, rootOverride string) (*NewProfileResult, error) {
	name, err := validProfileName(name)
	if err != nil {
		return nil, err
	}
	root, err := e.KnownRoot(family, rootOverride)
	if err != nil {
		return nil, err
	}
	dir, err := e.newProfileDir(root, name)
	if err != nil {
		return nil, err
	}
	return &NewProfileResult{Family: family, Name: name, Path: dir, Root: root,
		Warnings: []string{"registered in profiles.ini only; the browser's Profile Groups store was not touched"}}, nil
}

// resolveLogical finds a synced profile by id or exact name on the server.
func (e *Engine) resolveLogical(ctx context.Context, sel string) (id, name string, err error) {
	all, err := e.API.ListProfiles(ctx)
	if err != nil {
		return "", "", err
	}
	var hits []api.Profile
	for _, p := range all {
		if p.ID == sel || p.Name == sel {
			hits = append(hits, p)
		}
	}
	switch len(hits) {
	case 0:
		return "", "", fmt.Errorf("no synced profile matches %q", sel)
	case 1:
		return hits[0].ID, hits[0].Name, nil
	}
	return "", "", fmt.Errorf("%q matches several synced profiles; use the id", sel)
}

type CopyResult struct {
	Logical  string
	Family   string
	Name     string
	Path     string
	Root     string
	Restore  *RestoreResult
	Warnings []string
}

// CopyIntoNewProfile makes a one-time, unlinked copy of a synced profile: a new profile of the chosen browser
// filled from the common layer plus that browser's own native layer (when the server has one). Nothing maps
// the copy to the synced profile afterwards: later changes never travel in either direction.
func (e *Engine) CopyIntoNewProfile(ctx context.Context, sel, family, name, rootOverride string) (*CopyResult, error) {
	name, err := validProfileName(name)
	if err != nil {
		return nil, err
	}
	if family != discover.Firefox && family != discover.Waterfox {
		return nil, errors.New("the browser must be firefox or waterfox")
	}
	lid, lname, err := e.resolveLogical(ctx, sel)
	if err != nil {
		return nil, err
	}
	if err := e.CheckKey(ctx, lid); err != nil {
		return nil, err
	}
	common, err := e.API.Head(ctx, lid, "common")
	if err != nil {
		return nil, err
	}
	native, err := e.API.Head(ctx, lid, family)
	if err != nil {
		return nil, err
	}
	if common == "" && native == "" {
		return nil, errors.New("that synced profile has no uploaded content yet; sync it from the computer that has it first")
	}
	root, err := e.KnownRoot(family, rootOverride)
	if err != nil {
		return nil, err
	}
	dir, err := e.newProfileDir(root, name)
	if err != nil {
		return nil, err
	}
	res := &CopyResult{Logical: lname, Family: family, Name: name, Path: dir, Root: root}
	seedFrom := family
	if native == "" {
		seedFrom = discover.Firefox
		if family == discover.Firefox {
			seedFrom = discover.Waterfox
		}
	}
	if err := e.seedPlacesFromLayer(ctx, lid, seedFrom, dir); err != nil {
		res.Warnings = append(res.Warnings, "bookmarks were not applied ("+err.Error()+"); they arrive only if the profile is linked and restored after the browser ran once")
	}
	tmp := state.Mapping{Path: dir, Family: family, LogicalID: lid, LogicalName: lname} // never saved to the config
	rr, err := e.RestoreProfile(ctx, tmp, RestoreOpts{})
	if err != nil {
		return res, fmt.Errorf("the new profile was created at %s, but filling it failed: %w", dir, err)
	}
	res.Restore = rr
	res.Warnings = append(res.Warnings, rr.Apply.Warnings...)
	res.Warnings = append(res.Warnings, "registered in profiles.ini only; this copy is not linked and never syncs")
	return res, nil
}

type DeleteResult struct {
	Name      string
	Family    string
	Path      string
	Trash     string // where the folder was moved
	IniBackup string
	Unlinked  string // logical profile name the mapping pointed to, if any
}

// DeleteLocalProfile moves a local profile's folder into the trash (never removes it), takes it out of
// profiles.ini (a copy of the ini is kept) and removes its link. It refuses while the browser has the profile
// (or any profile of its folder) open, for profiles that belong to a Profile Group, for folders outside the
// browser's own profile folder, and when confirmName is given and differs from the profile's name.
func (e *Engine) DeleteLocalProfile(sel, confirmName string, checkName bool) (*DeleteResult, error) {
	ps, err := e.LocalProfiles()
	if err != nil {
		return nil, err
	}
	p, err := ResolveLocal(ps, sel)
	if err != nil {
		return nil, err
	}
	if checkName && confirmName != p.Name {
		return nil, fmt.Errorf("the confirmation does not match the profile's name %q", p.Name)
	}
	if p.Group != "" {
		return nil, fmt.Errorf("%q belongs to a Profile Group (selectable profiles); delete it from inside %s (about:profilemanager). foxsync never edits that store", p.Name, familyTitle(p.Family))
	}
	if !p.Exists {
		return nil, fmt.Errorf("the folder %s does not exist", p.Path)
	}
	clean := filepath.Clean(p.Path)
	root := filepath.Clean(p.Root)
	rel, err := filepath.Rel(root, clean)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("%s is outside %s; foxsync only deletes profiles that live inside the browser's profile folder", clean, root)
	}
	if fi, err := os.Lstat(clean); err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a plain profile folder", clean)
	}
	if in, why := inUse(clean); in {
		return nil, &ErrInUse{Why: why}
	}
	if other, busy := discover.RootInUse(root); busy {
		return nil, fmt.Errorf("%s is running with the profile %s in the same folder; close it first (a running browser rewrites profiles.ini when it exits and would bring the entry back)", familyTitle(p.Family), filepath.Base(other))
	}
	stamp := time.Now().Format("20060102-150405")
	if err := os.MkdirAll(e.St.TrashDir(), 0o700); err != nil {
		return nil, err
	}
	dest := filepath.Join(e.St.TrashDir(), stamp+"-"+p.Family+"-"+filepath.Base(clean))
	for i := 2; ; i++ {
		if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
			break
		}
		dest = fmt.Sprintf("%s-%d", filepath.Join(e.St.TrashDir(), stamp+"-"+p.Family+"-"+filepath.Base(clean)), i)
	}
	if err := os.Rename(clean, dest); err != nil {
		if errors.Is(err, syscall.EXDEV) {
			return nil, fmt.Errorf("cannot move %s into %s (different file systems); move or delete the folder by hand", clean, e.St.TrashDir())
		}
		return nil, err
	}
	bak, err := discover.UnregisterProfile(root, clean, stamp)
	if err != nil {
		_ = os.Rename(dest, clean) // put it back: nothing changed
		return nil, fmt.Errorf("could not take the profile out of profiles.ini, nothing was changed: %w", err)
	}
	res := &DeleteResult{Name: p.Name, Family: p.Family, Path: clean, Trash: dest, IniBackup: bak}
	if m := e.Cfg.Mapping(clean); m != nil {
		res.Unlinked = m.LogicalName
		kept := e.Cfg.Mappings[:0:0]
		for _, c := range e.Cfg.Mappings {
			if c.Path != clean {
				kept = append(kept, c)
			}
		}
		e.Cfg.Mappings = kept
		if err := e.St.SaveConfig(e.Cfg); err != nil {
			return res, fmt.Errorf("the profile was moved to the trash, but removing its link failed: %w", err)
		}
	}
	return res, nil
}
