// Package settingscopy copies browser settings and layout (not user or content data) from one local Firefox /
// Waterfox profile into others. What is and is not copied is fixed here and in filter.go; see DESIGN section 39.
//
// Everything is planned first (Run with DryRun lists exactly what would change), the touched files of each target
// are backed up, and only then written. Source and targets must be closed.
package settingscopy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/prefs"
)

type Category string

const (
	Layout     Category = "layout"
	Theme      Category = "theme"
	Prefs      Category = "prefs"
	Search     Category = "search"
	Containers Category = "containers"
	Extensions Category = "extensions"
)

// AllCategories in display order; DefaultCategories leaves out the opt-in extensions.
var AllCategories = []Category{Layout, Theme, Prefs, Search, Containers, Extensions}
var DefaultCategories = []Category{Layout, Theme, Prefs, Search, Containers}

// ParseCategories reads a comma separated list ("" = the defaults).
func ParseCategories(csv string) ([]Category, error) {
	if strings.TrimSpace(csv) == "" {
		return append([]Category(nil), DefaultCategories...), nil
	}
	var out []Category
	seen := map[Category]bool{}
	for _, p := range strings.Split(csv, ",") {
		c := Category(strings.ToLower(strings.TrimSpace(p)))
		ok := false
		for _, a := range AllCategories {
			ok = ok || a == c
		}
		if !ok {
			return nil, fmt.Errorf("unknown category %q (use: layout, theme, prefs, search, containers, extensions)", p)
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out, nil
}

// Profile is a source or target profile. New marks a target that does not exist yet (dry run of "new profile").
type Profile struct {
	Path    string
	Family  string
	Version string // compatibility.ini LastVersion, "" = unknown
	New     bool
}

// Change is one thing that is (or, in a dry run, would be) written.
type Change struct {
	Category Category `json:"category"`
	Kind     string   `json:"kind"`   // pref | file
	Name     string   `json:"name"`   // pref name or profile-relative path
	Action   string   `json:"action"` // add | change | replace
}

type TargetResult struct {
	Path    string   `json:"path"`
	Family  string   `json:"family"`
	Changes []Change `json:"changes"`
	Notes   []string `json:"notes,omitempty"`
	Backup  string   `json:"backup,omitempty"` // folder holding the previous version of every file that was replaced
}

// Extension is an add-on the source profile has installed in its own folder.
type Extension struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Active bool   `json:"active"`
	File   string `json:"file,omitempty"`
}

type Result struct {
	Source     string         `json:"source"`
	Categories []Category     `json:"categories"`
	DryRun     bool           `json:"dry_run"`
	Targets    []TargetResult `json:"targets"`
	Extensions []Extension    `json:"extensions,omitempty"`
}

// ErrRunning: the browser has the profile open.
type ErrRunning struct{ Path, Why string }

func (e *ErrRunning) Error() string {
	return fmt.Sprintf("close the browser first: the profile %s is in use (%s)", filepath.Base(e.Path), e.Why)
}

// ErrIncompatible: the files of the source cannot be used by the target browser.
type ErrIncompatible struct{ Msg string }

func (e *ErrIncompatible) Error() string { return e.Msg }

type Options struct {
	Categories []Category
	DryRun     bool
	BackupDir  string                          // where the backup folders go (required unless DryRun)
	InUse      func(dir string) (bool, string) // default discover.InUse
	Now        func() time.Time                // default time.Now
}

type op struct {
	ch     Change
	rel    string // file to back up / write (profile-relative), "" for prefs
	write  func(dst string) error
	isPref bool
}

// limits for a copied chrome/ folder
const (
	maxChromeFiles = 2000
	maxChromeBytes = 32 << 20
	maxFileBytes   = 16 << 20
)

// CheckSource refuses a source that is open in a browser or has nothing to read.
func CheckSource(src Profile, inUse func(string) (bool, string)) error {
	if inUse == nil {
		inUse = discover.InUse
	}
	if src.Family != discover.Firefox && src.Family != discover.Waterfox {
		return &ErrIncompatible{"the source is not a Firefox or Waterfox profile"}
	}
	if fi, err := os.Stat(src.Path); err != nil || !fi.IsDir() {
		return fmt.Errorf("the source profile folder %s does not exist", src.Path)
	}
	if busy, why := inUse(src.Path); busy {
		return &ErrRunning{src.Path, why}
	}
	return nil
}

// Run plans, backs up and applies. Any refusal (a browser running, an incompatible target) happens before the first
// write, for every target.
func Run(src Profile, targets []Profile, o Options) (*Result, error) {
	if len(o.Categories) == 0 {
		return nil, errors.New("choose at least one category to copy")
	}
	if len(targets) == 0 {
		return nil, errors.New("choose at least one target profile")
	}
	inUse, now := o.InUse, o.Now
	if inUse == nil {
		inUse = discover.InUse
	}
	if now == nil {
		now = time.Now
	}
	if err := CheckSource(src, inUse); err != nil {
		return nil, err
	}
	srcReal, _ := filepath.EvalSymlinks(src.Path)
	seen := map[string]bool{}
	for _, t := range targets {
		if t.Family != discover.Firefox && t.Family != discover.Waterfox {
			return nil, &ErrIncompatible{"a target is not a Firefox or Waterfox profile"}
		}
		if t.New {
			continue
		}
		real, err := filepath.EvalSymlinks(t.Path)
		if err != nil {
			return nil, fmt.Errorf("the target profile folder %s does not exist", t.Path)
		}
		if real == srcReal {
			return nil, errors.New("the source and a target are the same profile")
		}
		if seen[real] {
			return nil, errors.New("a target is listed twice")
		}
		seen[real] = true
		if busy, why := inUse(t.Path); busy {
			return nil, &ErrRunning{t.Path, why}
		}
		if err := compatible(src, t); err != nil {
			return nil, err
		}
	}
	for _, t := range targets {
		if t.New {
			if err := compatible(src, t); err != nil {
				return nil, err
			}
		}
	}
	res := &Result{Source: src.Path, Categories: o.Categories, DryRun: o.DryRun}
	has := map[Category]bool{}
	for _, c := range o.Categories {
		has[c] = true
	}
	sp, err := readSourcePrefs(src.Path)
	if err != nil {
		return nil, err
	}
	res.Extensions = sourceExtensions(src.Path)
	type planned struct {
		t   Profile
		ops []op
		tr  TargetResult
	}
	var plans []planned
	for _, t := range targets {
		ops, notes, err := plan(src, t, has, sp)
		if err != nil {
			return nil, err
		}
		tr := TargetResult{Path: t.Path, Family: t.Family, Notes: notes, Changes: []Change{}}
		for _, p := range ops {
			tr.Changes = append(tr.Changes, p.ch)
		}
		plans = append(plans, planned{t, ops, tr})
	}
	if o.DryRun {
		for _, p := range plans {
			res.Targets = append(res.Targets, p.tr)
		}
		return res, nil
	}
	if o.BackupDir == "" {
		return nil, errors.New("no backup folder given")
	}
	stamp := now().UTC().Format("20060102T150405Z")
	for _, p := range plans {
		if len(p.ops) > 0 {
			bk, err := backup(p.t.Path, p.ops, o.BackupDir, stamp)
			if err != nil {
				return nil, fmt.Errorf("could not back up %s first (nothing was changed there): %w", filepath.Base(p.t.Path), err)
			}
			p.tr.Backup = bk
		}
		if err := applyOps(p.t.Path, p.ops, sp); err != nil {
			return nil, fmt.Errorf("copying into %s stopped (%v); the previous files are in %s", filepath.Base(p.t.Path), err, p.tr.Backup)
		}
		res.Targets = append(res.Targets, p.tr)
	}
	return res, nil
}

var majorRe = regexp.MustCompile(`^(\d+)`)

func major(v string) int {
	if m := majorRe.FindStringSubmatch(strings.TrimSpace(v)); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// compatible: the same browser needs a target that is not older than the source (an older browser may not read
// newer files); Firefox and Waterfox have unrelated version numbers, so only the files that are shared between
// them are copied across (see plan).
func compatible(src, t Profile) error {
	if src.Family == t.Family && major(src.Version) > 0 && major(t.Version) > 0 && major(src.Version) > major(t.Version) {
		return &ErrIncompatible{fmt.Sprintf("the source was last used with a newer %s (%s) than the target (%s); update the target's browser first", src.Family, src.Version, t.Version)}
	}
	return nil
}

// ---- reading the source ----

type srcPrefs struct {
	m    prefs.Map
	have bool
}

func readSourcePrefs(dir string) (*srcPrefs, error) {
	out := &srcPrefs{m: prefs.Map{}}
	for _, name := range []string{"prefs.js", "user.js"} { // user.js wins, as in the browser
		b, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		m, _, err := prefs.Parse(b)
		if err != nil {
			return nil, fmt.Errorf("cannot read the source's %s: %w", name, err)
		}
		out.have = true
		for k, v := range m {
			out.m[k] = v
		}
	}
	return out, nil
}

type extJSON struct {
	Addons []struct {
		ID            string `json:"id"`
		Type          string `json:"type"`
		Active        bool   `json:"active"`
		Location      string `json:"location"`
		DefaultLocale struct {
			Name string `json:"name"`
		} `json:"defaultLocale"`
	} `json:"addons"`
}

func readExtensionsJSON(dir string) *extJSON {
	b, err := os.ReadFile(filepath.Join(dir, "extensions.json"))
	if err != nil {
		return nil
	}
	var e extJSON
	if json.Unmarshal(b, &e) != nil {
		return nil
	}
	return &e
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9@._{}+-]{1,200}$`)

// sourceExtensions lists the add-ons installed in the profile's own extensions folder (the ones that can be copied).
func sourceExtensions(dir string) []Extension {
	var out []Extension
	ej := readExtensionsJSON(dir)
	if ej == nil {
		return nil
	}
	for _, a := range ej.Addons {
		if a.Location != "app-profile" || !safeID.MatchString(a.ID) {
			continue
		}
		x := Extension{ID: a.ID, Name: a.DefaultLocale.Name, Type: a.Type, Active: a.Active}
		if fi, err := os.Lstat(filepath.Join(dir, "extensions", a.ID+".xpi")); err == nil && fi.Mode().IsRegular() {
			x.File = "extensions/" + a.ID + ".xpi"
		}
		out = append(out, x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ---- planning ----

func regularFile(path string) ([]byte, bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxFileBytes {
		return nil, false, nil
	}
	b, err := os.ReadFile(path)
	return b, err == nil, err
}

func plan(src, t Profile, has map[Category]bool, sp *srcPrefs) ([]op, []string, error) {
	var ops []op
	var notes []string
	tp := t.Path
	exists := func(rel string) bool {
		_, err := os.Lstat(filepath.Join(tp, filepath.FromSlash(rel)))
		return !t.New && err == nil
	}

	fileOp := func(cat Category, rel string, validate func([]byte) error) {
		if NeverCopy(rel) {
			return
		}
		b, ok, err := regularFile(filepath.Join(src.Path, filepath.FromSlash(rel)))
		if err != nil || !ok {
			if err == nil && cat != Extensions {
				notes = append(notes, "the source has no "+rel+", so nothing was copied for it")
			}
			return
		}
		if validate != nil {
			if err := validate(b); err != nil {
				notes = append(notes, "not copied: "+rel+" is not readable ("+err.Error()+")")
				return
			}
		}
		action := "add"
		if !t.New {
			if cur, ok, _ := regularFile(filepath.Join(tp, filepath.FromSlash(rel))); ok {
				if bytes.Equal(cur, b) {
					return
				}
				action = "replace"
			} else if exists(rel) {
				notes = append(notes, "not copied: "+rel+" in the target is not a plain file")
				return
			}
		}
		data := b
		ops = append(ops, op{ch: Change{cat, "file", rel, action}, rel: rel, write: func(dst string) error {
			return fsutil.WriteFileAtomic(dst, data, 0o600)
		}})
	}
	validJSON := func(b []byte) error {
		if !json.Valid(b) {
			return errors.New("not valid JSON")
		}
		return nil
	}

	if has[Layout] {
		fileOp(Layout, "xulstore.json", validJSON)
	}
	if has[Containers] {
		fileOp(Containers, "containers.json", validJSON)
	}
	if has[Search] {
		if src.Family != t.Family {
			notes = append(notes, "search engines were not copied: the engine list is specific to each browser")
		} else {
			fileOp(Search, "search.json.mozlz4", nil)
		}
	}
	if has[Theme] {
		n, err := chromeOps(src.Path, tp, t.New, &ops, &notes)
		if err != nil {
			return nil, nil, err
		}
		_ = n
	}
	if has[Extensions] {
		for _, x := range sourceExtensions(src.Path) {
			if x.File == "" {
				notes = append(notes, "extension "+x.ID+" has no .xpi file in the source profile, so it was not copied")
				continue
			}
			fileOp(Extensions, x.File, func(b []byte) error {
				if len(b) < 4 || string(b[:2]) != "PK" {
					return errors.New("not an add-on package")
				}
				return nil
			})
		}
		notes = append(notes, "copied extensions are not registered: the browser asks to enable them the next time it starts")
	}

	// prefs
	targetPrefs := prefs.Map{}
	tUser := prefs.Map{}
	if !t.New {
		if b, ok, err := regularFile(filepath.Join(tp, "prefs.js")); err != nil {
			return nil, nil, err
		} else if ok {
			m, _, err := prefs.Parse(b)
			if err != nil {
				return nil, nil, fmt.Errorf("cannot read %s: %w", filepath.Join(tp, "prefs.js"), err)
			}
			targetPrefs = m
		}
		if b, ok, _ := regularFile(filepath.Join(tp, "user.js")); ok {
			tUser, _, _ = prefs.Parse(b)
		}
	}
	themeOK := themeAvailable(tp, t.New)
	var names []string
	for k := range sp.m {
		names = append(names, k)
	}
	sort.Strings(names)
	var pc []Change
	for _, k := range names {
		v := sp.m[k]
		cat, _ := Classify(k, v)
		if cat == "" || !has[cat] {
			continue
		}
		if k == ThemeIDPref {
			if s, _ := v.(string); !themeOK(s) {
				notes = append(notes, "the theme add-on "+fmt.Sprint(v)+" is not installed in the target, so the theme itself was not copied (copy the extensions too, or install it there)")
				continue
			}
		}
		cur, found := targetPrefs[k]
		if found && cur == v {
			continue
		}
		act := "add"
		if found {
			act = "change"
		}
		if uv, ok := tUser[k]; ok && uv != v {
			notes = append(notes, "the target's user.js sets "+k+", which overrides the copied value")
		}
		pc = append(pc, Change{cat, "pref", k, act})
	}
	if len(pc) > 0 {
		for i, c := range pc {
			o := op{ch: c, isPref: true}
			if i == 0 {
				o.rel = "prefs.js"
			}
			ops = append(ops, o)
		}
	}
	if !sp.have && (has[Layout] || has[Theme] || has[Prefs]) {
		notes = append(notes, "the source has no prefs.js or user.js, so no preferences were copied")
	}
	return ops, notes, nil
}

// themeAvailable: a theme add-on id can be switched on in the target when the browser ships it or the target has it.
func themeAvailable(tp string, isNew bool) func(string) bool {
	known := map[string]bool{}
	if !isNew {
		if ej := readExtensionsJSON(tp); ej != nil {
			for _, a := range ej.Addons {
				known[a.ID] = true
			}
		}
	}
	return func(id string) bool {
		return id != "" && (known[id] || strings.HasSuffix(id, "@mozilla.org") || strings.HasSuffix(id, "@mozilla.com"))
	}
}

// chromeOps plans the copy of the chrome/ folder (userChrome.css, userContent.css, whatever they import).
func chromeOps(srcDir, tp string, isNew bool, ops *[]op, notes *[]string) (int, error) {
	root := filepath.Join(srcDir, "chrome")
	fi, err := os.Lstat(root)
	if err != nil || !fi.IsDir() {
		return 0, nil
	}
	count, total := 0, int64(0)
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(srcDir, p)
		rel = filepath.ToSlash(rel)
		if !d.Type().IsRegular() {
			*notes = append(*notes, "skipped "+rel+" (not a plain file)")
			return nil
		}
		if _, e := fsutil.SafeRel(rel); e != nil || NeverCopy(rel) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		count++
		total += info.Size()
		if count > maxChromeFiles || total > maxChromeBytes {
			return errors.New("the chrome folder is too large to copy (more than 2000 files or 32 MB)")
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		action := "add"
		if !isNew {
			if cur, err := os.ReadFile(filepath.Join(tp, filepath.FromSlash(rel))); err == nil {
				if bytes.Equal(cur, b) {
					return nil
				}
				action = "replace"
			}
		}
		*ops = append(*ops, op{ch: Change{Theme, "file", rel, action}, rel: rel, write: func(dst string) error {
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return err
			}
			return fsutil.WriteFileAtomic(dst, b, 0o600)
		}})
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

// ---- backup and apply ----

// backup copies the previous version of every file the operations replace into <backupDir>/settings-copy-<stamp>-<profile>/
// (same relative paths) and writes MANIFEST.txt listing what was replaced and what was newly created.
func backup(tp string, ops []op, backupDir, stamp string) (string, error) {
	if err := fsutil.MkdirPrivate(backupDir); err != nil {
		return "", err
	}
	name := "settings-copy-" + stamp + "-" + regexp.MustCompile(`[^A-Za-z0-9._-]`).ReplaceAllString(filepath.Base(tp), "_")
	dir := filepath.Join(backupDir, name)
	for i := 2; ; i++ {
		if err := os.Mkdir(dir, 0o700); err == nil {
			break
		} else if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		dir = filepath.Join(backupDir, name+"-"+strconv.Itoa(i))
	}
	var man strings.Builder
	fmt.Fprintf(&man, "foxsync settings-copy backup of %s\n", tp)
	fmt.Fprintf(&man, "files below were replaced; copy them back to the profile (browser closed) to undo\n")
	for _, o := range ops {
		if o.rel == "" {
			continue
		}
		cur := filepath.Join(tp, filepath.FromSlash(o.rel))
		b, err := os.ReadFile(cur)
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(&man, "created   %s\n", o.rel)
			continue
		}
		if err != nil {
			return "", err
		}
		dst := filepath.Join(dir, "files", filepath.FromSlash(o.rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return "", err
		}
		if err := fsutil.WriteFileAtomic(dst, b, 0o600); err != nil {
			return "", err
		}
		fmt.Fprintf(&man, "replaced  %s\n", o.rel)
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(dir, "MANIFEST.txt"), []byte(man.String()), 0o600); err != nil {
		return "", err
	}
	return dir, nil
}

func applyOps(tp string, ops []op, sp *srcPrefs) error {
	var prefOps []Change
	for _, o := range ops {
		if o.isPref {
			prefOps = append(prefOps, o.ch)
			continue
		}
		dst, err := fsutil.ResolveUnder(tp, o.rel)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := o.write(dst); err != nil {
			return err
		}
	}
	if len(prefOps) == 0 {
		return nil
	}
	path := filepath.Join(tp, "prefs.js")
	cur := prefs.Map{}
	if b, err := os.ReadFile(path); err == nil {
		m, _, perr := prefs.Parse(b)
		if perr != nil {
			return perr
		}
		cur = m
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, c := range prefOps {
		if v, ok := sp.m[c.Name]; ok {
			cur[c.Name] = v
		}
	}
	return fsutil.WriteFileAtomic(path, prefs.Serialise(cur), 0o600)
}
