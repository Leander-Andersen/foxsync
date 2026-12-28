package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/state"
)

// The trash (DESIGN section 23): deleted profile folders are moved to <data>/trash/<stamp>-<family>-<dir>, with a
// sidecar "<entry>.foxsync.json" that remembers the profile's name and root so it can be restored.

type trashMeta struct {
	Name   string `json:"name"`
	Family string `json:"family"`
	Root   string `json:"root"`
	Dir    string `json:"dir"`
	Group  bool   `json:"group,omitempty"`
	// LogicalID / LogicalName: the synced profile this folder was linked to when it was trashed (restore links it again).
	LogicalID   string `json:"logical_id,omitempty"`
	LogicalName string `json:"logical_name,omitempty"`
	// Chromium-family profiles only (chromium_delete.go)
	Chromium *chromiumTrash `json:"chromium,omitempty"`
}

const trashMetaSuffix = ".foxsync.json"

func writeTrashMeta(dest string, m trashMeta) error {
	b, _ := json.Marshal(m)
	return fsutil.WriteFileAtomic(dest+trashMetaSuffix, b, 0o600)
}

func readTrashMeta(dest string) (trashMeta, error) {
	var m trashMeta
	b, err := os.ReadFile(dest + trashMetaSuffix)
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	return m, err
}

type TrashEntry struct {
	Entry     string `json:"entry"` // folder name inside the trash; what restore-trash takes
	Name      string `json:"name"`
	Family    string `json:"family"`
	Dir       string `json:"dir"`
	Root      string `json:"root,omitempty"`
	TrashedAt int64  `json:"trashed_at,omitempty"` // unix ms
	Path      string `json:"path"`
	Size      int64  `json:"size"`                  // bytes in the folder (links are not followed)
	LogicalID string `json:"logical_id,omitempty"`  // the synced profile it was linked to, if any
	Synced    string `json:"synced_name,omitempty"` // that synced profile's name
}

// dirSize adds up the regular files below dir; symbolic links are never followed.
func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// ListTrash lists the profile folders in foxsync's trash, newest first.
func (e *Engine) ListTrash() ([]TrashEntry, error) {
	e.FinishChromiumDeletes()
	ents, err := os.ReadDir(e.St.TrashDir())
	if errors.Is(err, os.ErrNotExist) {
		return []TrashEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []TrashEntry{}
	for _, d := range ents {
		if !d.IsDir() || strings.HasSuffix(d.Name(), trashMetaSuffix) {
			continue
		}
		t := TrashEntry{Entry: d.Name(), Path: filepath.Join(e.St.TrashDir(), d.Name())}
		// <yyyymmdd-hhmmss>-<family>-<dir>[-n]
		parts := strings.SplitN(d.Name(), "-", 4)
		if len(parts) == 4 {
			if ts, err := time.ParseInLocation("20060102-150405", parts[0]+"-"+parts[1], time.Local); err == nil {
				t.TrashedAt = ts.UnixMilli()
			}
			t.Family, t.Dir = parts[2], parts[3]
		}
		t.Name = t.Dir
		if b, err := os.ReadFile(t.Path + trashMetaSuffix); err == nil {
			var m trashMeta
			if json.Unmarshal(b, &m) == nil {
				t.Name, t.Family, t.Root, t.Dir = m.Name, m.Family, m.Root, m.Dir
				t.LogicalID, t.Synced = m.LogicalID, m.LogicalName
			}
		}
		if t.Family != discover.Firefox && t.Family != discover.Waterfox && !discover.IsChromium(t.Family) {
			continue
		}
		t.Size = dirSize(t.Path)
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Entry > out[j].Entry })
	return out, nil
}

type RestoreTrashResult struct {
	Name   string `json:"name"`
	Family string `json:"family"`
	Path   string `json:"path"`
	Root   string `json:"root,omitempty"`
	// Relinked: the folder was linked to its synced profile again (first transfer intent "merge"). LinkNote says why
	// not when it was linked before the trash but could not be linked now (the folder is restored either way).
	Relinked bool   `json:"relinked,omitempty"`
	Synced   string `json:"synced_name,omitempty"`
	LinkNote string `json:"link_note,omitempty"`
}

// selectTrash finds one trash entry by its entry name or by the profile's name (which must be unambiguous).
func (e *Engine) SelectTrash(sel string) (TrashEntry, error) { return e.selectTrash(sel) }

func (e *Engine) selectTrash(sel string) (TrashEntry, error) {
	list, err := e.ListTrash()
	if err != nil {
		return TrashEntry{}, err
	}
	var hit []TrashEntry
	for _, t := range list {
		if t.Entry == sel {
			hit = []TrashEntry{t}
			break
		}
		if t.Name == sel {
			hit = append(hit, t)
		}
	}
	if len(hit) == 0 {
		return TrashEntry{}, fmt.Errorf("nothing in the trash matches %q (see: foxsync trash list)", sel)
	}
	if len(hit) > 1 {
		return TrashEntry{}, fmt.Errorf("%q matches several trashed profiles; use the entry name from: foxsync trash list", sel)
	}
	return hit[0], nil
}

// RestoreTrash moves a trashed profile folder back into its browser's profile folder and registers it again
// (profiles.ini and the group store). sel is the trash entry name or the profile's name. Allowed while the
// browser runs (it only adds); a name that is taken gets " (restored)" appended.
func (e *Engine) RestoreTrash(ctx context.Context, sel string) (*RestoreTrashResult, error) {
	t, err := e.selectTrash(sel)
	if err != nil {
		return nil, err
	}
	if discover.IsChromium(t.Family) {
		return e.restoreChromium(ctx, t)
	}
	root := t.Root
	if root != "" {
		if root, err = e.KnownRoot(t.Family, root); err != nil {
			root = ""
		}
	}
	if root == "" {
		if root, err = e.KnownRoot(t.Family, ""); err != nil {
			return nil, err
		}
	}
	dir := t.Dir
	if dir == "" || strings.ContainsAny(dir, "/\\") || dir == "." || dir == ".." {
		return nil, errors.New("the trash entry has no usable folder name")
	}
	dest := filepath.Join(root, dir)
	for i := 2; ; i++ {
		if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
			break
		}
		dest = filepath.Join(root, fmt.Sprintf("%s-%d", dir, i))
	}
	name := t.Name
	taken := map[string]bool{}
	if ps, err := e.LocalProfiles(); err == nil {
		for _, p := range ps {
			if p.Root == root {
				taken[p.Name] = true
			}
		}
	}
	for base, i := name, 2; taken[name]; i++ {
		name = fmt.Sprintf("%s (restored %d)", base, i-1)
	}
	if err := e.moveBack(t, root, dest, name); err != nil {
		return nil, err
	}
	res := &RestoreTrashResult{Name: name, Family: t.Family, Path: dest, Root: root}
	e.audit("trash restored", "entry", t.Entry, "name", name, "path", dest)
	if t.LogicalID != "" {
		lr, err := e.LinkWith(ctx, dest, "", t.LogicalID, state.TransferMerge)
		if err != nil {
			res.LinkNote = fmt.Sprintf("restored, but not synced to %q again: %v", t.Synced, err)
		} else {
			res.Relinked, res.Synced = true, lr.Mapping.LogicalName
			e.audit("trash restore relinked", "path", dest, "logical", t.LogicalID)
		}
	}
	return res, nil
}

// RegisterStray lists a profile-looking folder that neither profiles.ini nor the group store knows (an
// "unregistered" profile in discovery) in both again. name "" uses the folder's name without the random prefix.
func (e *Engine) RegisterStray(sel, name string) (*NewProfileResult, error) {
	ps, err := e.LocalProfiles()
	if err != nil {
		return nil, err
	}
	p, err := ResolveLocal(ps, sel)
	if err != nil {
		return nil, err
	}
	if p.NotInSwitcher { // listed in profiles.ini only: same as `profile add-to-switcher`
		if _, _, err := e.AddToSwitcher(p.Path); err != nil {
			return nil, err
		}
		return &NewProfileResult{Family: p.Family, Name: p.Name, Path: p.Path, Root: p.Root}, nil
	}
	if !p.Unregistered {
		return nil, fmt.Errorf("%s is already registered", p.Path)
	}
	if in, why := inUse(p.Path); in { // only adds an entry for this folder: it must not be open itself
		return nil, &ErrInUse{Why: why}
	}
	_, unlock, lerr := e.lockPath(context.Background(), p.Path)
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	if name == "" {
		name = p.Name
		if i := strings.IndexByte(name, '.'); i > 0 && i == 8 {
			name = name[i+1:]
		}
	}
	name, err = validProfileName(name)
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, q := range ps {
		if q.Root == p.Root {
			taken[q.Name] = true
		}
	}
	for base, i := name, 2; taken[name]; i++ {
		name = fmt.Sprintf("%s (%d)", base, i)
	}
	if err := registerEverywhere(p.Root, name, p.Path, time.Now().Format("20060102-150405")); err != nil {
		return nil, err
	}
	e.markOwned(p.Path) // registered by foxsync: it may list this folder again by itself if it drops out later
	return &NewProfileResult{Family: p.Family, Name: name, Path: p.Path, Root: p.Root,
		Warnings: withRunningNote(nil, p.Root, p.Family)}, nil
}

// moveBack renames the trashed folder to dest and lists it in the browser again; on failure it stays in the trash.
func (e *Engine) moveBack(t TrashEntry, root, dest, name string) error {
	_, unlock, lerr := e.lockPath(context.Background(), dest)
	if lerr != nil {
		return lerr
	}
	defer unlock()
	if err := os.Rename(t.Path, dest); err != nil {
		return err
	}
	if err := registerEverywhere(root, name, dest, time.Now().Format("20060102-150405")); err != nil {
		_ = os.Rename(dest, t.Path)
		return fmt.Errorf("could not register the profile again, it stays in the trash: %w", err)
	}
	_ = os.Remove(t.Path + trashMetaSuffix)
	return nil
}
