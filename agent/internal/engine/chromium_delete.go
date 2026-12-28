package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/platform"
	"foxsync/internal/state"
)

// Deleting a Chromium-family profile (DESIGN section 53.9): the folder goes to foxsync's trash and the browser's
// profile list, Local State, loses the entry. The sidecar in the trash keeps the entry for a restore and, until both
// steps are done, says which of the two was going on, so that an interrupted one is finished or undone.

type chromiumTrash struct {
	Entry   json.RawMessage `json:"entry,omitempty"`   // profile.info_cache.<folder>; empty when it was not listed
	Pending string          `json:"pending,omitempty"` // "delete" or "restore" while it is half done
	Target  string          `json:"target,omitempty"`  // restore: the folder name it goes back to
}

// ChromiumKeepReason says why a Chromium-family profile cannot be deleted from foxsync ("" = it can). ps is every
// discovered profile.
func ChromiumKeepReason(p discover.Profile, ps []discover.Profile) string {
	if !discover.IsChromium(p.Family) {
		return ""
	}
	t := discover.BrowserTitle(p.Family)
	const way = " Stop syncing is the way to take it out of foxsync."
	switch {
	case discover.SingleProfile(p.Family):
		return t + " has one profile of its own, which cannot be deleted." + way
	case filepath.Base(p.Path) == "Default":
		return t + "'s Default profile cannot be deleted." + way
	}
	for _, q := range ps {
		if q.Root == p.Root && q.Path != p.Path && q.Exists {
			return ""
		}
	}
	return "This is " + t + "'s only profile, so it cannot be deleted." + way
}

var errLocalStateForm = errors.New("foxsync does not know the form of this browser's Local State file, so nothing was changed")

// editLocalState applies change to profile.* of the browser's Local State: a timestamped copy first, then one atomic
// write that keeps every other key. It returns the copy's path ("" when nothing had to change).
func editLocalState(root string, change func(prof, infoCache map[string]any) (bool, error)) (string, error) {
	path := filepath.Join(root, "Local State")
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return "", errLocalStateForm
	}
	prof, _ := doc["profile"].(map[string]any)
	ic, _ := prof["info_cache"].(map[string]any)
	if ic == nil {
		return "", errLocalStateForm
	}
	for _, v := range ic {
		if _, ok := v.(map[string]any); !ok {
			return "", errLocalStateForm
		}
	}
	for _, k := range []string{"last_active_profiles", "profiles_order"} {
		if v, ok := prof[k]; ok {
			if _, list := v.([]any); !list {
				return "", errLocalStateForm
			}
		}
	}
	if v, ok := prof["last_used"]; ok {
		if _, s := v.(string); !s {
			return "", errLocalStateForm
		}
	}
	changed, err := change(prof, ic)
	if err != nil || !changed {
		return "", err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	bak := path + ".foxsync-bak-" + time.Now().Format("20060102-150405.000")
	for i := 1; ; i++ {
		if _, err := os.Lstat(bak); err != nil {
			break
		}
		bak = path + ".foxsync-bak-" + time.Now().Format("20060102-150405.000") + fmt.Sprintf("-%d", i)
	}
	if err := fsutil.WriteFileAtomic(bak, b, 0o600); err != nil {
		return "", fmt.Errorf("could not keep a copy of Local State, nothing was changed: %w", err)
	}
	pruneBackups(path+".foxsync-bak-", 10)
	return bak, fsutil.WriteFileAtomic(path, bytes.TrimSuffix(buf.Bytes(), []byte("\n")), 0o600)
}

func unlistChromium(root, dir string) (string, error) {
	return editLocalState(root, func(prof, ic map[string]any) (bool, error) {
		_, changed := ic[dir]
		delete(ic, dir)
		for _, k := range []string{"last_active_profiles", "profiles_order"} {
			list, _ := prof[k].([]any)
			kept := []any{}
			for _, v := range list {
				if v != dir {
					kept = append(kept, v)
				}
			}
			if len(kept) != len(list) {
				prof[k], changed = kept, true
			}
		}
		if prof["last_used"] == dir {
			next := "Default"
			if _, ok := ic[next]; !ok {
				for name := range ic {
					if next == "Default" || name < next {
						next = name
					}
				}
			}
			prof["last_used"], changed = next, true
		}
		return changed, nil
	})
}

func listChromium(root, dir string, entry json.RawMessage) error {
	var v map[string]any
	dec := json.NewDecoder(bytes.NewReader(entry))
	dec.UseNumber()
	if len(entry) == 0 || dec.Decode(&v) != nil {
		v = map[string]any{"name": dir}
	}
	_, err := editLocalState(root, func(prof, ic map[string]any) (bool, error) {
		if _, ok := ic[dir]; ok {
			return false, nil
		}
		names := map[any]bool{}
		for _, o := range ic {
			names[o.(map[string]any)["name"]] = true
		}
		if base, ok := v["name"].(string); ok {
			for i := 1; names[v["name"]]; i++ {
				v["name"] = fmt.Sprintf("%s (restored %d)", base, i)
			}
		}
		ic[dir] = v
		if order, ok := prof["profiles_order"].([]any); ok {
			prof["profiles_order"] = append(order, dir)
		}
		// the browser names its next folder from this counter and removes folders nobody lists
		n := chromiumNumber(dir)
		if c, ok := prof["profiles_created"].(json.Number); ok {
			if have, err := c.Int64(); err == nil && int(have) <= n {
				prof["profiles_created"] = n + 1
			}
		}
		return true, nil
	})
	return err
}

// chromiumNumber is N of "Profile N", or -1.
func chromiumNumber(dir string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(dir, "Profile "))
	if err != nil || n < 1 || dir != "Profile "+strconv.Itoa(n) {
		return -1
	}
	return n
}

// deleteChromium is the Chromium half of DeleteLocalProfile; the caller holds the folder's lock and has checked that
// it is a plain folder inside root and not open.
func (e *Engine) deleteChromium(p discover.Profile, clean, root, dest string) (string, error) {
	if in, why := discover.ChromiumInUse(root); in {
		return "", &ErrInUse{Why: why}
	}
	dir := filepath.Base(clean)
	var entry json.RawMessage
	// look before anything moves: the file must be one foxsync knows
	if _, err := editLocalState(root, func(_, ic map[string]any) (bool, error) {
		if v, ok := ic[dir]; ok {
			entry, _ = json.Marshal(v)
		}
		return false, nil
	}); err != nil {
		return "", err
	}
	tm := trashMeta{Name: p.Name, Family: p.Family, Root: root, Dir: dir, Chromium: &chromiumTrash{Entry: entry, Pending: "delete"}}
	if m := e.Cfg.Mapping(clean); m != nil {
		tm.LogicalID, tm.LogicalName = m.LogicalID, m.LogicalName
	}
	if err := writeTrashMeta(dest, tm); err != nil {
		return "", err
	}
	if err := os.Rename(clean, dest); err != nil {
		_ = os.Remove(dest + trashMetaSuffix)
		if platform.IsCrossDevice(err) {
			return "", fmt.Errorf("cannot move %s into %s (different file systems); move or delete the folder by hand", clean, e.St.TrashDir())
		}
		return "", err
	}
	bak, err := unlistChromium(root, dir)
	if err != nil {
		if os.Rename(dest, clean) == nil {
			_ = os.Remove(dest + trashMetaSuffix)
		}
		return "", fmt.Errorf("could not take the profile out of Local State, nothing was changed: %w", err)
	}
	tm.Chromium.Pending = ""
	_ = writeTrashMeta(dest, tm)
	return bak, nil
}

// restoreChromium moves a trashed Chromium-family profile back and lists it again. The browser must be closed: it
// writes its own Local State when it ends.
func (e *Engine) restoreChromium(ctx context.Context, t TrashEntry) (*RestoreTrashResult, error) {
	root := ""
	for _, r := range discover.ChromiumRoots(e.St.Env.Home, e.Cfg.ExtraRoots) {
		if r.Family == t.Family && (root == "" || filepath.Clean(r.Path) == filepath.Clean(t.Root)) {
			root = filepath.Clean(r.Path)
		}
	}
	if root == "" || chromiumNumber(t.Dir) < 0 {
		return nil, fmt.Errorf("foxsync cannot tell where this %s profile goes; it stays in the trash", discover.BrowserTitle(t.Family))
	}
	if in, why := discover.ChromiumInUse(root); in {
		return nil, &ErrInUse{Why: why}
	}
	tm, err := readTrashMeta(t.Path)
	if err != nil || tm.Chromium == nil {
		return nil, errors.New("the trash entry has lost its note; it stays in the trash")
	}
	listed := map[string]bool{}
	if _, err := editLocalState(root, func(_, ic map[string]any) (bool, error) {
		for k := range ic {
			listed[k] = true
		}
		return false, nil
	}); err != nil {
		return nil, err
	}
	dir := t.Dir
	for n := 1; ; n++ {
		if _, err := os.Lstat(filepath.Join(root, dir)); errors.Is(err, os.ErrNotExist) && !listed[dir] {
			break
		}
		dir = "Profile " + strconv.Itoa(n)
	}
	dest := filepath.Join(root, dir)
	_, unlock, lerr := e.lockPath(ctx, dest)
	if lerr != nil {
		return nil, lerr
	}
	tm.Chromium.Pending, tm.Chromium.Target = "restore", dir
	err = writeTrashMeta(t.Path, tm)
	if err == nil {
		err = os.Rename(t.Path, dest)
	}
	if err == nil {
		if err = listChromium(root, dir, tm.Chromium.Entry); err != nil {
			_ = os.Rename(dest, t.Path)
		}
	}
	if err != nil {
		tm.Chromium.Pending, tm.Chromium.Target = "", ""
		_ = writeTrashMeta(t.Path, tm)
		unlock()
		return nil, fmt.Errorf("could not register the profile again, it stays in the trash: %w", err)
	}
	_ = os.Remove(t.Path + trashMetaSuffix)
	unlock()
	name := t.Name
	if names, _, err := discover.ReadLocalState(root); err == nil && names[dir] != "" {
		name = names[dir]
	}
	res := &RestoreTrashResult{Name: name, Family: t.Family, Path: dest, Root: root}
	e.audit("trash restored", "entry", t.Entry, "name", name, "path", dest)
	if t.LogicalID != "" {
		lr, err := e.LinkWith(ctx, dest, "", t.LogicalID, state.TransferMerge)
		if err != nil {
			res.LinkNote = fmt.Sprintf("restored, but not synced to %q again: %v", t.Synced, err)
		} else {
			res.Relinked, res.Synced = true, lr.Mapping.LogicalName
		}
	}
	return res, nil
}

// FinishChromiumDeletes finishes or undoes a delete or restore that was cut off half way. A browser that is open is
// left alone until it is closed.
func (e *Engine) FinishChromiumDeletes() {
	notes, _ := filepath.Glob(filepath.Join(e.St.TrashDir(), "*"+trashMetaSuffix))
	for _, note := range notes {
		e.finishChromium(strings.TrimSuffix(note, trashMetaSuffix))
	}
}

func (e *Engine) finishChromium(trashed string) {
	tm, err := readTrashMeta(trashed)
	if err != nil || tm.Chromium == nil || tm.Chromium.Pending == "" {
		return
	}
	dir := tm.Dir
	if tm.Chromium.Pending == "restore" {
		dir = tm.Chromium.Target
	}
	if chromiumNumber(dir) < 0 || !filepath.IsAbs(tm.Root) {
		return
	}
	src := filepath.Join(tm.Root, dir)
	_, unlock, lerr := e.lockPath(context.Background(), src)
	if lerr != nil {
		return
	}
	defer unlock()
	if tm, err = readTrashMeta(trashed); err != nil || tm.Chromium == nil || tm.Chromium.Pending == "" { // done meanwhile
		return
	}
	if in, _ := discover.ChromiumInUse(tm.Root); in {
		return
	}
	inTrash, there := dirExists(trashed), dirExists(src)
	switch {
	case tm.Chromium.Pending == "delete" && inTrash && !there: // moved, still listed: finish
		if _, err := unlistChromium(tm.Root, dir); err != nil {
			return
		}
		e.dropTrashedLink(src)
	case tm.Chromium.Pending == "delete" && !inTrash: // nothing had moved: undo
		_ = os.Remove(trashed + trashMetaSuffix)
		return
	case tm.Chromium.Pending == "restore" && !inTrash && there: // moved back: finish
		if listChromium(tm.Root, dir, tm.Chromium.Entry) != nil {
			return
		}
		_ = os.Remove(trashed + trashMetaSuffix)
		return
	}
	tm.Chromium.Pending, tm.Chromium.Target = "", ""
	_ = writeTrashMeta(trashed, tm)
}

func (e *Engine) dropTrashedLink(path string) {
	if e.Cfg.Mapping(path) == nil {
		return
	}
	var dropped []state.Mapping
	if e.updateCfg(func(c *state.Config) error {
		dropped = dropMappingsWhere(c, func(x state.Mapping) bool { return x.Path == path })
		return nil
	}) == nil {
		e.forgetMappingState(dropped)
	}
}
