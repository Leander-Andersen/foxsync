package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/platform"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Local profile management (DESIGN section 20): create an empty browser profile, copy a synced profile into a
// new unlinked one, delete a local profile (to the trash, never removed). All of them work only inside the
// browsers' own profile roots (discover.DefaultRoots plus the configured extra roots) and register profiles in
// the classic profiles.ini and, when the root has one, the "Profile Groups" sqlite store of Waterfox 6 /
// Firefox 138+ (which that browser's profile selector lists; DESIGN section 23).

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
	for _, r := range discover.NewProfileRoots(e.St.Env.Home, e.Cfg.ExtraRoots) {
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

// rootGuard refuses while a browser of the family runs in the root: it rewrites profiles.ini and its
// Profile Groups store when it exits and would drop what foxsync wrote.
func rootGuard(root, family string) error {
	if p, busy := discover.RootInUse(root); busy {
		return fmt.Errorf("Close %s first: it rewrites its profile list when it exits (%s is in use)", familyTitle(family), filepath.Base(p))
	}
	return nil
}

// runningNote is the extra warning of an add made while a browser of the family runs in the root: it may only show
// the new profile after a restart ("" = nothing runs there).
func runningNote(root, family string) string {
	if _, busy := discover.RootInUse(root); !busy {
		return ""
	}
	t := familyTitle(family)
	return t + " is running: the new profile may need a restart of " + t + " to show up"
}

// withRunningNote appends runningNote to warnings when it applies.
func withRunningNote(w []string, root, family string) []string {
	if n := runningNote(root, family); n != "" {
		return append(w, n)
	}
	return w
}

// registerEverywhere lists the profile folder where the browser looks: in the root's Profile Groups store
// (row + storeID pref, no profiles.ini entry, like Firefox's own members) when it has one, else in profiles.ini
// (DESIGN section 27).
func registerEverywhere(root, name, dir, stamp string) error {
	return discover.RegisterNew(root, name, filepath.Base(dir), stamp)
}

// AddToSwitcher makes a local profile that only profiles.ini lists show up in the browser's profile switcher
// (store row + storeID pref; the duplicate profiles.ini entry goes unless it is a default). Refused while the
// browser runs. The daemon also does this by itself for synced profiles (EnsureSwitcher).
func (e *Engine) AddToSwitcher(sel string) (*discover.SwitcherResult, *discover.Profile, error) {
	ps, err := e.LocalProfiles()
	if err != nil {
		return nil, nil, err
	}
	p, err := ResolveLocal(ps, sel)
	if err != nil {
		return nil, nil, err
	}
	if !p.NotInSwitcher {
		return nil, p, fmt.Errorf("%s is already in the profile switcher (or its root has no Profile Groups store)", p.Name)
	}
	if err := rootGuard(p.Root, p.Family); err != nil {
		return nil, p, err
	}
	res, err := discover.AddToSwitcher(p.Root, p.Path, time.Now().Format("20060102-150405"))
	return res, p, err
}

// markOwned remembers (durably, in the config) that foxsync made or registered this profile folder. Best effort:
// without the marker the folder is only flagged, never re-registered by itself, which is the safe side.
func (e *Engine) markOwned(dir string) {
	if e.Cfg == nil || e.St == nil {
		return
	}
	_ = e.updateCfg(func(c *state.Config) error { c.MarkOwned(dir); return nil })
}

// SwitcherFix is one synced profile that EnsureSwitcher repaired: added to the browser's profile switcher, or (when
// Registered) listed in the browser's profile list again.
type SwitcherFix struct {
	Name, Family, Path string
	Registered         bool
	Res                *discover.SwitcherResult
	IniBackup          string // copy of profiles.ini taken before a re-register ("" = none)
}

// UnregisteredFlag is a synced profile whose folder dropped out of the browser's profile list but that foxsync did
// not make itself: it may have been removed there on purpose, so it is only reported (GUI problem with
// "Re-register" and "Unlink", plus one notification).
type UnregisteredFlag struct {
	Name, Family, Path, Logical string
}

// EnsureSwitcher repairs the browser-side listing of every SYNCED (mapped) profile, automatically and with backups:
//   - one that only profiles.ini lists (while the root has a Profile Groups store) is added to that switcher: a
//     profile you sync is one you want to pick (same steps and backups as AddToSwitcher);
//   - one that dropped out of the browser's profile list altogether (Unregistered) is listed again through
//     RegisterStray, but ONLY when foxsync made or registered that folder itself (Config.OwnedDirs). Any other one
//     is returned in flagged instead, because the user may have removed it in the browser's profile manager on
//     purpose. A copy of profiles.ini is kept before a re-register.
//
// Re-registering only adds an entry, so it also happens while the browser runs (unless that very folder is in
// use); adding a profiles.ini-only profile to the switcher removes an entry and waits for the browser to close
// (skipped and retried on a later call). Profiles that are not synced are never touched.
func (e *Engine) EnsureSwitcher() (fixed []SwitcherFix, flagged []UnregisteredFlag, errs []error) {
	if len(e.Cfg.Mappings) == 0 {
		return nil, nil, nil
	}
	ps, err := e.LocalProfiles()
	if err != nil {
		return nil, nil, []error{err}
	}
	synced := map[string]string{}
	for _, m := range e.Cfg.Mappings {
		synced[filepath.Clean(m.Path)] = m.LogicalName
	}
	stamp := time.Now().Format("20060102-150405")
	for _, p := range ps {
		logical, ok := synced[filepath.Clean(p.Path)]
		if !ok {
			continue
		}
		switch {
		case p.Unregistered && p.Exists:
			if !e.Cfg.Owns(p.Path) {
				flagged = append(flagged, UnregisteredFlag{Name: p.Name, Family: p.Family, Path: p.Path, Logical: logical})
				continue
			}
			if in, _ := discover.InUse(p.Path); in { // only adds an entry: a browser elsewhere in the root does not matter
				continue
			}
			bak := ""
			if b, err := os.ReadFile(filepath.Join(p.Root, "profiles.ini")); err == nil {
				bak = filepath.Join(p.Root, "profiles.ini.foxsync-bak-"+stamp)
				if err := fsutil.WriteFileAtomic(bak, b, 0o600); err != nil {
					errs = append(errs, fmt.Errorf("%s (%s): could not back up profiles.ini, not re-registering: %w", p.Name, p.Family, err))
					continue
				}
			}
			if _, err := e.RegisterStray(p.Path, ""); err != nil {
				errs = append(errs, fmt.Errorf("%s (%s): %w", p.Name, p.Family, err))
				continue
			}
			fixed = append(fixed, SwitcherFix{Name: p.Name, Family: p.Family, Path: p.Path, Registered: true, IniBackup: bak})
		case p.NotInSwitcher:
			if _, busy := discover.RootInUse(p.Root); busy {
				continue
			}
			res, err := discover.AddToSwitcher(p.Root, p.Path, stamp)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s (%s): %w", p.Name, p.Family, err))
				continue
			}
			fixed = append(fixed, SwitcherFix{Name: p.Name, Family: p.Family, Path: p.Path, Res: res})
		}
	}
	return fixed, flagged, errs
}

// PickerFix is one profile-picker repair in a browser root (DESIGN section 41).
type PickerFix struct {
	Family, Root string
	discover.AnchorChange
}

// EnsurePickers keeps every browser root's profile picker usable: a Profile Groups store with member folders always
// has its profiles.ini pointer, and the install defaults name a folder that exists. Automatic, with backups; a root
// whose browser runs is skipped (busy=true) and retried on the next pass.
func (e *Engine) EnsurePickers() (fixed []PickerFix, errs []error) {
	return EnsurePickersIn(e.St.Env.Home, e.Cfg.ExtraRoots)
}

// EnsurePickersIn is EnsurePickers without an engine: it only reads and repairs local files, so the daemon runs it
// also while syncing is paused, before enrolment and while the server cannot be reached.
func EnsurePickersIn(home string, extraRoots []discover.Root) (fixed []PickerFix, errs []error) {
	stamp := time.Now().Format("20060102-150405")
	for _, r := range discover.DefaultRoots(home, extraRoots) {
		if _, err := os.Stat(r.Path); err != nil {
			continue
		}
		if _, busy := discover.RootInUse(r.Path); busy {
			continue
		}
		ch, err := discover.EnsureAnchor(r.Path, stamp)
		for _, c := range ch {
			fixed = append(fixed, PickerFix{Family: r.Family, Root: r.Path, AnchorChange: c})
		}
		if err != nil && !errors.Is(err, discover.ErrRootBusy) {
			errs = append(errs, fmt.Errorf("%s (%s): %w", r.Path, r.Family, err))
		}
	}
	return fixed, errs
}

// newProfileDir creates a profile folder in root and registers it in profiles.ini and the group store. It only
// ADDS, so it works while a browser of that family runs in the root (DESIGN section 54); refused when the name is
// taken.
func (e *Engine) newProfileDir(root, family, name string) (dir string, err error) {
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
	if err := registerEverywhere(root, name, dir, time.Now().Format("20060102-150405")); err != nil {
		_ = os.Remove(dir) // empty, ours
		return "", err
	}
	e.markOwned(dir)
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
	if discover.IsChromium(family) {
		return e.createChromiumEmpty(family, name, rootOverride)
	}
	root, err := e.KnownRoot(family, rootOverride)
	if err != nil {
		return nil, err
	}
	dir, err := e.newProfileDir(root, family, name)
	if err != nil {
		return nil, err
	}
	return &NewProfileResult{Family: family, Name: name, Path: dir, Root: root,
		Warnings: withRunningNote([]string{"registered in profiles.ini" + groupNote(root)}, root, family)}, nil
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
	if discover.IsChromium(family) {
		return nil, errors.New("one-off copies into a new Chromium-family profile are not available yet; add the synced profile to the browser instead")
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
	dir, err := e.newProfileDir(root, family, name)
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
	if err := e.seedPlacesAny(ctx, lid, seedFrom, dir); err != nil {
		res.Warnings = append(res.Warnings, "bookmarks were not applied ("+err.Error()+"); this copy is not synced, so they are not added later")
	}
	tmp := state.Mapping{Path: dir, Family: family, LogicalID: lid, LogicalName: lname} // never saved to the config
	rr, err := e.RestoreProfile(ctx, tmp, RestoreOpts{})
	if err != nil {
		return res, fmt.Errorf("the new profile was created at %s, but filling it failed: %w", dir, err)
	}
	res.Restore = rr
	res.Warnings = append(res.Warnings, rr.Apply.Warnings...)
	res.Warnings = append(res.Warnings, snapshot.SignInNotices(dir)...)
	res.Warnings = append(res.Warnings, "registered in profiles.ini"+groupNote(root)+"; this copy is not synced and never syncs")
	res.Warnings = withRunningNote(res.Warnings, root, family)
	return res, nil
}

type DeleteResult struct {
	Name        string
	Family      string
	Path        string
	Trash       string // where the folder was moved
	IniBackup   string
	StoreBackup string // copy of the Profile Groups store taken before its row was removed ("" = no store)
	Unlinked    string // logical profile name the mapping pointed to, if any
	LogicalID   string // id of that synced profile, if any
}

// DeleteLocalProfile moves a local profile's folder into the trash (never removes it), takes it out of
// profiles.ini (a copy of the ini is kept) and removes its link. It refuses while the browser has the profile
// (or any profile of its folder) open, for profiles that belong to a Profile Group, for folders outside the
// browser's own profile folder, and when confirmName is given and differs from the profile's name.
func (e *Engine) DeleteLocalProfile(sel, confirmName string, checkName bool) (*DeleteResult, error) {
	e.FinishChromiumDeletes()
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
	if !p.Exists {
		return nil, fmt.Errorf("the folder %s does not exist", p.Path)
	}
	if why := ChromiumKeepReason(*p, ps); why != "" {
		return nil, errors.New(why)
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
	// a daemon or CLI push/pull/restore of this profile must not be writing while it moves
	_, unlock, lerr := e.lockPath(context.Background(), clean)
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	if in, why := inUse(clean); in {
		return nil, &ErrInUse{Why: why}
	}
	if err := rootGuard(root, p.Family); err != nil {
		return nil, err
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
	var bak, sbak string
	if discover.IsChromium(p.Family) {
		if bak, err = e.deleteChromium(*p, clean, root, dest); err != nil {
			return nil, err
		}
	} else {
		if err := os.Rename(clean, dest); err != nil {
			if platform.IsCrossDevice(err) {
				return nil, fmt.Errorf("cannot move %s into %s (different file systems); move or delete the folder by hand", clean, e.St.TrashDir())
			}
			return nil, err
		}
		bak, err = discover.UnregisterProfile(root, clean, stamp)
		if errors.Is(err, discover.ErrNotListed) && (p.Group != "" || p.Unregistered) {
			bak, err = "", nil // a group-only member or a stray folder has no profiles.ini entry
		}
		if err != nil {
			_ = os.Rename(dest, clean) // put it back: nothing changed
			return nil, fmt.Errorf("could not take the profile out of profiles.ini, nothing was changed: %w", err)
		}
		sbak, err = discover.RemoveFromStore(root, clean, stamp)
		if err != nil {
			if bak != "" { // put profiles.ini back too
				if b, rerr := os.ReadFile(bak); rerr == nil {
					_ = fsutil.WriteFileAtomic(filepath.Join(root, "profiles.ini"), b, 0o644)
				}
			}
			_ = os.Rename(dest, clean)
			return nil, fmt.Errorf("could not take the profile out of the Profile Groups store, nothing was changed: %w", err)
		}
	}
	for _, n := range e.St.Notices() { // a "deleted on the server" notice for this folder is settled by trashing it
		if filepath.Clean(n.Path) == clean {
			_, _ = e.St.DismissNotice(n.ID)
		}
	}
	tm := trashMeta{Name: p.Name, Family: p.Family, Root: root, Dir: filepath.Base(clean), Group: p.Group != ""}
	if m := e.Cfg.Mapping(clean); m != nil {
		tm.LogicalID, tm.LogicalName = m.LogicalID, m.LogicalName
	}
	if !discover.IsChromium(p.Family) { // deleteChromium has written its own, with more in it
		_ = writeTrashMeta(dest, tm)
	}
	res := &DeleteResult{Name: p.Name, Family: p.Family, Path: clean, Trash: dest, IniBackup: bak, StoreBackup: sbak}
	_ = e.updateCfg(func(c *state.Config) error { // the folder is gone: forget that foxsync made it
		kept := c.OwnedDirs[:0:0]
		for _, d := range c.OwnedDirs {
			if filepath.Clean(d) != clean {
				kept = append(kept, d)
			}
		}
		c.OwnedDirs = kept
		return nil
	})
	if m := e.Cfg.Mapping(clean); m != nil {
		res.Unlinked, res.LogicalID = m.LogicalName, m.LogicalID
		var dropped []state.Mapping
		if err := e.updateCfg(func(c *state.Config) error {
			dropped = dropMappingsWhere(c, func(x state.Mapping) bool { return x.Path == clean })
			return nil
		}); err != nil {
			return res, fmt.Errorf("the profile was moved to the trash, but removing its link failed: %w", err)
		}
		e.forgetMappingState(dropped)
	}
	return res, nil
}

func groupNote(root string) string {
	if discover.StoreOf(root) != "" {
		return " and in the Profile Groups store (a backup of the store was kept)"
	}
	return ""
}
