package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"time"

	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/state"
)

// New profiles of the Chromium family (DESIGN section 53.6): a folder "Profile N" in the browser's user-data
// directory, listed in its Local State so the browser shows it in the profile picker.

// ChromiumRoot picks the user-data directory of a Chromium-family browser for a new profile: the override when it is a
// known one, else the first known directory that has a Local State (the browser was started once).
func (e *Engine) ChromiumRoot(browser, override string) (string, error) {
	if !discover.IsChromium(browser) {
		return "", errors.New("the browser must be one of chromium, chrome, brave, vivaldi, edge, opera, operagx")
	}
	// making a profile rewrites Local State, which on Windows holds the browser's key: link an existing one instead
	if runtime.GOOS == "windows" {
		return "", fmt.Errorf("foxsync cannot make a new %s profile on Windows; make it in %s, then sync it", discover.BrowserTitle(browser), discover.BrowserTitle(browser))
	}
	if discover.SingleProfile(browser) {
		return "", fmt.Errorf("foxsync cannot make a new %s profile; open %s once and sync the profile it has", discover.BrowserTitle(browser), discover.BrowserTitle(browser))
	}
	var known []string
	for _, r := range discover.ChromiumRoots(e.St.Env.Home, e.Cfg.ExtraRoots) {
		if r.Family == browser {
			known = append(known, filepath.Clean(r.Path))
		}
	}
	if override != "" {
		abs, err := filepath.Abs(override)
		if err != nil {
			return "", err
		}
		for _, k := range known {
			if k == filepath.Clean(abs) {
				return k, nil
			}
		}
		return "", fmt.Errorf("%s is not a %s folder foxsync knows (see: foxsync profiles)", override, discover.BrowserTitle(browser))
	}
	for _, k := range known {
		if _, err := os.Stat(filepath.Join(k, "Local State")); err == nil {
			return k, nil
		}
	}
	return "", fmt.Errorf("no %s folder with a Local State was found; start %s once, or pass --root <dir>", discover.BrowserTitle(browser), discover.BrowserTitle(browser))
}

// reserveChromiumProfile creates the next "Profile N" folder and lists it in the user-data directory's Local State
// (profile.info_cache, profile.profiles_order) in ONE atomic write that also sets profile.profiles_created to N+1, keeping
// every other key. The browser must not run. Chromium's own counter (profile.profiles_created) names the next folder
// without looking at the disk, and a profile it creates at a path nobody lists is deleted as an orphan (checked in
// chrome/browser/profiles/profile_manager.cc: GenerateNextProfileDirectoryPath bumps the counter only, CreateMultiProfileAsync
// skips listed paths), so the counter must move past every folder foxsync makes. N starts at the counter, and moves up past
// folders that exist or are listed. A timestamped copy of the old Local State is kept (the last ten).
func reserveChromiumProfile(root, name string) (string, error) {
	path := filepath.Join(root, "Local State")
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return "", fmt.Errorf("Local State cannot be read, not changed: %w", err)
	}
	prof, _ := doc["profile"].(map[string]any)
	if prof == nil {
		prof = map[string]any{}
		doc["profile"] = prof
	}
	ic, _ := prof["info_cache"].(map[string]any)
	if ic == nil {
		ic = map[string]any{}
		prof["info_cache"] = ic
	}
	n := 1
	if c, ok := prof["profiles_created"].(json.Number); ok {
		if v, err := c.Int64(); err == nil && v > 1 && v < 1_000_000 {
			n = int(v)
		}
	}
	var dir string
	for ; ; n++ {
		dir = "Profile " + strconv.Itoa(n)
		if _, listed := ic[dir]; listed {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, dir)); err == nil {
			continue
		}
		break
	}
	if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
		return "", err
	}
	ic[dir] = map[string]any{"name": name, "is_using_default_name": false, "is_ephemeral": false, "avatar_icon": "chrome://theme/IDR_PROFILE_AVATAR_26", "active_time": float64(time.Now().Unix())}
	if ord, ok := prof["profiles_order"].([]any); ok {
		prof["profiles_order"] = append(ord, dir)
	}
	prof["profiles_created"] = n + 1
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		_ = os.Remove(filepath.Join(root, dir))
		return "", err
	}
	bak := path + ".foxsync-bak-" + time.Now().Format("20060102-150405.000")
	for i := 1; ; i++ { // two changes within the same millisecond must not overwrite the first backup
		if _, err := os.Lstat(bak); err != nil { // free (or not checkable: the write below then fails on its own)
			break
		}
		bak = path + ".foxsync-bak-" + time.Now().Format("20060102-150405.000") + fmt.Sprintf("-%d", i)
	}
	if err := fsutil.WriteFileAtomic(bak, b, 0o600); err == nil {
		pruneBackups(path+".foxsync-bak-", 10)
	}
	if err := fsutil.WriteFileAtomic(path, bytes.TrimSuffix(buf.Bytes(), []byte("\n")), 0o600); err != nil {
		_ = os.Remove(filepath.Join(root, dir))
		return "", err
	}
	return filepath.Join(root, dir), nil
}

// pruneBackups keeps the newest n files named prefix*.
func pruneBackups(prefix string, n int) {
	m, _ := filepath.Glob(prefix + "*")
	sort.Strings(m)
	for len(m) > n {
		_ = os.Remove(m[0])
		m = m[1:]
	}
}

// newChromiumProfileDir creates a profile folder in root and lists it. Refused while the browser runs.
func (e *Engine) newChromiumProfileDir(root, name string) (string, error) {
	if in, why := discover.ChromiumInUse(root); in {
		return "", &ErrInUse{Why: why + "; close the browser first"}
	}
	dir, err := reserveChromiumProfile(root, name)
	if err != nil {
		return "", err
	}
	e.markOwned(dir)
	return dir, nil
}

// ChromiumRoots lists, for the GUI, the user-data directories a new profile of the browser can go to.
func (e *Engine) ChromiumRoots(browser string) []string {
	var out []string
	for _, r := range discover.ChromiumRoots(e.St.Env.Home, e.Cfg.ExtraRoots) {
		if r.Family != browser || discover.SingleProfile(browser) || runtime.GOOS == "windows" {
			continue
		}
		if _, err := os.Stat(filepath.Join(r.Path, "Local State")); err == nil {
			out = append(out, r.Path)
		}
	}
	return out
}

func (e *Engine) createChromiumEmpty(browser, name, rootOverride string) (*NewProfileResult, error) {
	root, err := e.ChromiumRoot(browser, rootOverride)
	if err != nil {
		return nil, err
	}
	dir, err := e.newChromiumProfileDir(root, name)
	if err != nil {
		return nil, err
	}
	return &NewProfileResult{Family: browser, Name: name, Path: dir, Root: root,
		Warnings: []string{"listed in the browser's Local State"}}, nil
}

func (e *Engine) createChromiumVariant(ctx context.Context, maps []state.Mapping, browser, rootOverride string) (*VariantResult, error) {
	src := maps[0]
	if f := e.ProfileFamily(ctx, src.LogicalID); f != "" && f != discover.FamilyChromium {
		return nil, e.checkSameFamily(ctx, src.LogicalID, browser)
	}
	root, err := e.ChromiumRoot(browser, rootOverride)
	if err != nil {
		return nil, err
	}
	dir, err := e.newChromiumProfileDir(root, src.LogicalName)
	if err != nil {
		return nil, err
	}
	res := &VariantResult{Created: true, Root: root}
	m := state.Mapping{Path: filepath.Clean(dir), Family: browser, LogicalID: src.LogicalID, LogicalName: src.LogicalName}
	if err := e.fillChromium(ctx, m, res); err != nil {
		return res, err
	}
	return res, nil
}

// fillChromium links an empty Chromium profile folder and restores the synced profile into it.
func (e *Engine) fillChromium(ctx context.Context, m state.Mapping, res *VariantResult) error {
	if err := e.updateCfg(func(c *state.Config) error { c.SetMapping(m); return nil }); err != nil {
		return err
	}
	res.Mapping = m
	rr, err := e.RestoreProfile(ctx, m, RestoreOpts{})
	if err != nil {
		return fmt.Errorf("profile registered at %s, but filling it failed: %w", m.Path, err)
	}
	res.Restore = rr
	res.Warnings = append(res.Warnings, rr.Apply.Warnings...)
	return nil
}
