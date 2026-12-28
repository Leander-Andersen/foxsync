package snapshot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"foxsync/internal/chromium"
	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/prefs"
)

// The Chromium family (DESIGN section 53). The profile folder (Default, Profile 1, ...) is staged with the Chromium
// rules of the policy: Bookmarks becomes the bookmark tree, Preferences becomes single settings (never the ones the
// browser protects with a MAC), History is copied consistently, and everything the policy does not list is left alone.

// WalkChromium lists the regular files of a Chromium profile folder that the Chromium rules do not exclude.
func WalkChromium(profileDir string, pol *policy.Policy, fn func(rel string, abs string, fi fs.FileInfo, res policy.Result) error) error {
	return walkChromium(profileDir, pol, nil, fn)
}

func walkChromium(profileDir string, pol *policy.Policy, link func(rel, target string) error, fn func(rel string, abs string, fi fs.FileInfo, res policy.Result) error) error {
	root := walkRoot(profileDir)
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(profileDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if pol.PruneChromiumDir(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			if r := pol.ClassifyChromiumFile(rel); link != nil && r.Target != policy.Exclude {
				return link(rel, r.Target) // never followed
			}
			return nil
		}
		res := pol.ClassifyChromiumFile(rel)
		if res.Target == policy.Exclude {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		return fn(rel, p, fi, res)
	})
}

// rawChromeHandler says a file carries a chrome* handler (any letter case) that is not its own: chromeprefs belongs to
// Preferences, chromebookmarks to Bookmarks, chromehistory to History. Such a file is never staged or written as a raw file.
func rawChromeHandler(handler, rel string) bool {
	h := strings.ToLower(handler)
	if !strings.HasPrefix(h, "chrome") {
		return false
	}
	switch h {
	case "chromeprefs":
		return rel != "Preferences"
	case "chromebookmarks":
		return rel != "Bookmarks"
	case "chromehistory":
		return rel != "History"
	}
	return true
}

// StageChromium is StageWith for a Chromium-family profile folder. The file index is not used (the few files that sync
// are small next to a Firefox profile). A SQLite database goes through VACUUM INTO; one the browser holds locked
// (it keeps History in exclusive mode) is deferred while the browser runs, exactly like on the Firefox side.
func StageChromium(profileDir, stageRoot string, pol *policy.Policy, opts StageOpts) (*Staged, error) {
	if fi, err := os.Stat(profileDir); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", profileDir)
	}
	if err := fsutil.MkdirPrivate(stageRoot); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(stageRoot, "stage-")
	if err != nil {
		return nil, err
	}
	s := &Staged{Dir: dir, Fam: FamChromium, Files: map[string]*StagedFile{}, Exts: map[string]*StagedExt{}, Prefs: map[string]prefs.Map{policy.Common: {}, policy.Native: {}},
		rec: map[string]*IndexEntry{}, byRel: map[string]*StagedFile{}}
	ok := false
	defer func() {
		if !ok {
			s.Cleanup()
		}
	}()
	waitLeft := opts.LiveWait
	if waitLeft <= 0 {
		waitLeft = LiveBusyTotal
	}
	n := 0
	err = walkChromium(profileDir, pol, s.skipLink, func(rel, abs string, fi fs.FileInfo, res policy.Result) error {
		if err := opts.ended(); err != nil {
			return err
		}
		if fi.Size() > maxFileSize() {
			s.skipTooLarge(rel, res.Target)
			return nil
		}
		if rawChromeHandler(res.Handler, rel) {
			s.skip(rel, res.Target, "a policy rule gave it a handler that belongs to another file")
			return nil
		}
		switch {
		case rel == "Preferences": // whatever the policy says, never as a raw file (its protection section is the browser's own)
			return s.stageChromePrefs(abs, pol)
		case rel == "Bookmarks":
			b, err := readSteady(abs)
			if err != nil {
				return err
			}
			tree, err := chromium.DecodeBookmarks(b)
			if err != nil {
				return err
			}
			if err := tree.ValidateChromium(); err != nil {
				return fmt.Errorf("Bookmarks: %w", err)
			}
			s.Bookmarks = tree
			return nil
		}
		n++
		dst := filepath.Join(dir, fmt.Sprintf("f%06d", n))
		fail := func(err error) error {
			if !skippableFile(rel, res, err) {
				return err
			}
			_ = os.Remove(dst)
			s.Deferred = append(s.Deferred, DeferredFile{Rel: rel, Target: res.Target, Reason: oneLineReason(err)})
			return nil
		}
		if isSQLiteFile(abs) {
			if opts.ReadOnly {
				held, err := backupFromCopy(abs, dst, opts.Live)
				if err != nil {
					return fail(err)
				}
				if held {
					s.Deferred = append(s.Deferred, DeferredFile{Rel: rel, Target: res.Target})
					return nil
				}
			} else if !opts.Live {
				if err := places.Backup(abs, dst); err != nil {
					return fail(err)
				}
			} else {
				wait := min(LiveBusyEach, waitLeft)
				t0 := time.Now()
				if err := places.BackupWait(abs, dst, wait); err != nil {
					if !places.IsBusy(err) {
						return fail(err)
					}
					waitLeft = max(0, waitLeft-time.Since(t0))
					s.Deferred = append(s.Deferred, DeferredFile{Rel: rel, Target: res.Target})
					return nil
				}
			}
		} else if fi, err = copySteady(abs, dst, fi); err != nil {
			return fail(err)
		}
		st, err := os.Stat(dst)
		if err != nil {
			return err
		}
		s.Files[rel] = &StagedFile{StagePath: dst, Mode: fi.Mode().Perm(), MTime: fi.ModTime().Unix(), Size: st.Size(), Target: res.Target, Handler: res.Handler}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(s.Deferred, func(i, j int) bool { return s.Deferred[i].Rel < s.Deferred[j].Rel })
	ok = true
	return s, nil
}

// stageChromePrefs splits the Preferences file into single settings, per layer, without the MAC-protected ones.
func (s *Staged) stageChromePrefs(abs string, pol *policy.Policy) error {
	b, err := readSteady(abs)
	if err != nil {
		return err
	}
	doc, err := chromium.ParsePrefs(b)
	if err != nil {
		return err
	}
	s.stageStore(filepath.Dir(abs), doc)
	s.stageSites(doc)
	tracked := chromium.TrackedNames(doc)
	s.tracked, s.heldPrefs = tracked, map[string]bool{}
	for name, txt := range chromium.Flatten(doc) {
		if chromium.Tracked(tracked, name) {
			s.LeftPrefs++
			continue
		}
		target := pol.ClassifyChromiumPref(name)
		if target != policy.Exclude && policy.ChromiumHeld(name, txt) {
			s.heldPrefs[name] = true
			target = policy.Exclude
		}
		switch target {
		case policy.Common:
			s.Prefs[policy.Common][name] = txt
		case policy.Native:
			s.Prefs[policy.Native][name] = txt
		default:
			s.LeftPrefs++
		}
	}
	return nil
}

// CarryChromiumPrefs takes over from the base what this profile cannot speak about: a setting that acts on data
// (policy.ChromiumActs), one whose value here is one
// that is never sent, or one this browser protects with a MAC while another of the family does not. Left out, the merge
// would read it as removed here and remove it everywhere.
func (s *Staged) CarryChromiumPrefs(man, base *Manifest, target string) {
	if base == nil {
		return
	}
	for name, v := range base.Prefs {
		acts := policy.ChromiumActs(name)
		if strings.HasPrefix(name, "foxsync.") || !acts && policy.HardExcludedChromiumPref(name) {
			continue
		}
		if _, have := man.Prefs[name]; have || !(acts || s.heldPrefs[name] || chromium.Tracked(s.tracked, name)) {
			continue
		}
		if man.Prefs == nil {
			man.Prefs = map[string]any{}
		}
		man.Prefs[name] = v
	}
}

// MaterialiseChromium writes the layers into a Chromium profile folder (the browser is closed, a backup exists).
// Everything is validated before the first write. Files and settings the policy does not sync are never touched.
func MaterialiseChromium(in ApplyInput) (*ApplyResult, error) {
	res := &ApplyResult{}
	in.written = new([]string)
	k := &keeper{in: in, res: res, seen: map[string]bool{}}
	type job struct {
		rel   string
		entry FileEntry
		res   policy.Result
	}
	var jobs []job
	owner := map[string]string{}
	for target, m := range in.Layers {
		for rel, e := range m.Files {
			if _, err := fsutil.SafeRel(rel); err != nil {
				return nil, err
			}
			r := in.Pol.ClassifyChromiumFile(rel)
			if r.Target == policy.Exclude || rawChromeHandler(r.Handler, rel) || rel == "Preferences" || rel == "Bookmarks" {
				res.Warnings = append(res.Warnings, "ignored path in snapshot that is not synced here: "+rel)
				continue
			}
			if r.Target != target {
				// a file belongs to the layer the policy puts it in (History: the browser's own; Custom Dictionary: common)
				res.Warnings = append(res.Warnings, fmt.Sprintf("ignored %s in the %s layer: the policy puts it in another layer", rel, target))
				continue
			}
			if prev, dup := owner[rel]; dup {
				return nil, fmt.Errorf("path %s appears in both %s and %s", rel, prev, target)
			}
			owner[rel] = target
			jobs = append(jobs, job{rel, e, r})
		}
	}
	for _, j := range jobs {
		if k.linked(j.rel) {
			continue
		}
		dst, err := fsutil.ResolveUnder(in.ProfileDir, j.rel)
		if err != nil {
			return nil, err
		}
		if k.kept(j.rel) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return nil, err
		}
		if strings.EqualFold(j.res.Handler, "chromehistory") || j.rel == "History" {
			if err := writeChromeHistory(in, dst, j.rel, j.entry, res); err != nil {
				return nil, fmt.Errorf("restore %s: %w", j.rel, err)
			}
			continue
		}
		if err := writeEntry(in, dst, j.rel, j.entry, j.res); err != nil {
			return nil, fmt.Errorf("restore %s: %w", j.rel, err)
		}
		res.Written++
	}
	// files of an applied layer that are not in the snapshot go away (never History, Preferences, Bookmarks)
	err := WalkChromium(in.ProfileDir, in.Pol, func(rel, abs string, fi fs.FileInfo, r policy.Result) error {
		if _, applied := in.Layers[r.Target]; !applied || r.Handler != "" || rel == "Preferences" || rel == "Bookmarks" || rel == "History" {
			return nil
		}
		if _, inSnap := owner[rel]; inSnap || k.kept(rel) {
			return nil
		}
		if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		res.Deleted++
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !k.kept("Preferences") {
		if err := writeChromePrefs(in, res); err != nil {
			return nil, err
		}
	}
	// the Bookmarks file is rewritten whole, so one that stays gets no bookmarks
	if m := in.Layers[policy.Common]; m != nil && m.Bookmarks != nil && !k.kept("Bookmarks") {
		path := filepath.Join(in.ProfileDir, "Bookmarks")
		local, err := fsutil.ReadIfThere(path)
		if err != nil {
			return nil, err
		}
		if err := m.Bookmarks.ValidateChromium(); err != nil {
			return nil, err
		}
		out, err := chromium.EncodeBookmarks(m.Bookmarks, local)
		if err != nil {
			return nil, err
		}
		mode := fs.FileMode(0o600)
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
		if err := fsutil.WriteFileAtomic(path, out, mode); err != nil {
			return nil, err
		}
	}
	return res, flushWritten(in)
}

// writeChromeHistory replaces the History database with the snapshot's, unless this browser cannot read it: a database
// whose last compatible version is above the local one's version would be thrown away by an older browser.
func writeChromeHistory(in ApplyInput, dst, rel string, e FileEntry, res *ApplyResult) error {
	tmp := dst + ".foxsync-new"
	_ = os.Remove(tmp)
	defer os.Remove(tmp)
	own := in
	own.written = nil // flushed below, before it is moved
	if err := writeEntry(own, tmp, rel, e, policy.Result{}); err != nil {
		return err
	}
	if _, comp, err := chromium.HistoryVersion(tmp); err == nil {
		if lv, _, lerr := chromium.HistoryVersion(dst); lerr == nil && comp > lv {
			res.Warnings = append(res.Warnings, fmt.Sprintf("history not applied: the synced history needs a newer browser (database version %d needed, this one has %d)", comp, lv))
			return nil
		}
	}
	for _, side := range []string{"-journal", "-wal", "-shm"} {
		_ = os.Remove(dst + side)
	}
	if err := flushFile(tmp); err != nil {
		return err
	}
	if err := fsutil.Rename(tmp, dst); err != nil {
		return err
	}
	res.Written++
	return nil
}

// writeChromePrefs writes the settings of the applied layers into Preferences and removes the synced settings of those
// layers that the snapshot no longer has. Settings the policy does not sync, and every setting the browser protects
// with a MAC, stay exactly as they are (and so does the protection section itself).
func writeChromePrefs(in ApplyInput, res *ApplyResult) error {
	if in.Layers[policy.Common] == nil && in.Layers[policy.Native] == nil && in.Layers[policy.Mapped] == nil {
		return nil
	}
	path := filepath.Join(in.ProfileDir, "Preferences")
	doc := map[string]any{}
	mode := fs.FileMode(0o600)
	if b, err := fsutil.ReadIfThere(path); err != nil {
		return err
	} else if b != nil {
		d, perr := chromium.ParsePrefs(b)
		if perr != nil {
			return fmt.Errorf("the profile's Preferences cannot be read, not changed: %w", perr)
		}
		doc = d
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
	}
	tracked := chromium.TrackedNames(doc)
	want := map[string]string{}
	for _, m := range in.Layers {
		for name, v := range m.Prefs {
			txt, ok := v.(string)
			if !ok || in.Pol.ClassifyChromiumPref(name) == policy.Exclude || chromium.Tracked(tracked, name) || policy.ChromiumHeld(name, txt) {
				continue
			}
			want[name] = txt
		}
	}
	var remove []string
	for name, have := range chromium.Flatten(doc) {
		t := in.Pol.ClassifyChromiumPref(name)
		if t == policy.Exclude || chromium.Tracked(tracked, name) {
			continue
		}
		if policy.ChromiumHeld(name, have) { // what is never sent is never overwritten either
			delete(want, name)
			continue
		}
		m, applied := in.Layers[t]
		if !applied {
			continue
		}
		// a version saved by the short list knows nothing about the other settings
		if m.V < ManifestVersionChromeAll && !policy.ChromiumFirstList(name) {
			continue
		}
		if _, keep := want[name]; !keep {
			remove = append(remove, name)
		}
	}
	sites := false
	if cm := in.Layers[policy.Common]; cm != nil {
		sites = writeSites(doc, cm.Prefs, time.Now())
	}
	if len(want) == 0 && len(remove) == 0 && !sites {
		return nil
	}
	if err := chromium.ApplySettings(doc, want, remove); err != nil {
		return err
	}
	out, err := chromium.Marshal(doc)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, out, mode)
}

// WriteHistoryCopy writes a layer's History database to dst, a file of foxsync's own: what another browser's history
// is read from (design 115). Nothing else of the layer is written.
func WriteHistoryCopy(dst string, e FileEntry, in ApplyInput) error {
	in.written = nil
	if err := writeEntry(in, dst, "History", e, policy.Result{}); err != nil {
		return err
	}
	return flushFile(dst)
}
