package snapshot

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/prefs"
)

// ApplyInput describes a materialisation. Layers maps policy.Common / policy.Native to the
// manifest being applied; a target that is absent is left alone entirely (files and prefs).
type ApplyInput struct {
	ProfileDir string
	Pol        *policy.Policy
	Layers     map[string]*Manifest
	Blob       func(id string) ([]byte, error) // verified plaintext chunk
	// Platform: browser family -> Gecko platform version, for deciding which layer a local
	// extension that the snapshot lacks belongs to.
	Platform map[string]string
	// Unchanged (optional) says that the file already on disk has exactly the content of the entry, so writing it again
	// (decrypting and rewriting every chunk) is skipped. Never asked for prefs.js, SQLite files or the extensions
	// handler's files, which are always rewritten.
	Unchanged func(rel string, e FileEntry) bool
	// Unstageable (optional): the files the last staging could not take, with why (Staged.Unstageable). They and every
	// file over the size limit stay exactly as they are: neither overwritten nor removed.
	Unstageable map[string]string
	// Same (optional): what needs no writing, because the profile holds it already.
	Same *Same
	// Bookmarks (optional): what places.sqlite must hold after this apply, instead of the bookmarks in Layers.
	Bookmarks *places.Tree
	// BookmarksLate (optional) is called right before a places.sqlite is replaced by one that could not take the bookmarks:
	// from then on the file must not be read as "the owner deleted them", whatever happens next.
	BookmarksLate func()
	placed        *placed
	warn          func(string)
	written       *[]string // files put in place that are not on the disk yet
}

// placed is what became of the bookmarks when places.sqlite was put in place.
type placed struct {
	res *places.ApplyResult
	err error
}

// bookmarks are those a places.sqlite of this apply must hold.
func (in ApplyInput) bookmarks() *places.Tree {
	if m := in.Layers[policy.Common]; in.Bookmarks == nil && m != nil {
		return m.Bookmarks
	}
	return in.Bookmarks
}

type ApplyResult struct {
	Written, Deleted int
	Skipped          int // files that already had the right content
	Bookmarks        *places.ApplyResult
	// BookmarksPending: the applied common layer has bookmarks that could not be written (the profile has no
	// places.sqlite yet, or it could not be changed). The caller records it and retries once the browser ran.
	BookmarksPending bool
	// Unreceived: files the snapshot lists and the policy leaves out (DESIGN section 72).
	Unreceived []string
	// Kept names the local files that were left as they are (each also has a warning).
	Kept      []string
	KeptPaths []string // the same, paths only
	Warnings  []string
	// Held are the add-on databases that were not written; the caller remembers and warns.
	Held []HeldUnit
}

// keeper decides which local files an apply leaves alone: those whose content no snapshot holds.
type keeper struct {
	in   ApplyInput
	res  *ApplyResult
	seen map[string]bool
}

// linked says whether rel is a link or lies behind one, and reports it once as not received: nothing is written or
// removed through a link.
func (k *keeper) linked(rel string) bool {
	at := fsutil.LinkAt(k.in.ProfileDir, rel)
	if at == "" {
		return false
	}
	if !k.seen[rel] {
		k.seen[rel] = true
		why := at + " is a link, which foxsync does not follow"
		k.res.Kept = append(k.res.Kept, rel+" ("+why+")")
		k.res.KeptPaths = append(k.res.KeptPaths, rel)
		k.res.Warnings = append(k.res.Warnings, "not received on this computer: "+rel+" ("+why+")")
	}
	return true
}

// kept says whether the local file rel must stay as it is, and says so once.
func (k *keeper) kept(rel string) bool {
	if k.linked(rel) || k.seen[rel] {
		return true
	}
	fi, err := os.Lstat(filepath.Join(k.in.ProfileDir, filepath.FromSlash(rel)))
	if err != nil || !fi.Mode().IsRegular() {
		for _, side := range []string{"-wal", "-shm", "-journal"} {
			if db, ok := strings.CutSuffix(rel, side); ok && policy.IsSQLiteName(db) && k.kept(db) {
				return true
			}
		}
		return false
	}
	why := k.in.Unstageable[rel]
	if fi.Size() > maxFileSize() {
		why = tooLarge()
	}
	if why == "" {
		for _, side := range []string{"-wal", "-shm", "-journal"} {
			if db, ok := strings.CutSuffix(rel, side); ok && policy.IsSQLiteName(db) && k.kept(db) {
				return true
			}
		}
		return false
	}
	k.seen[rel] = true
	k.res.Kept = append(k.res.Kept, rel+" ("+why+")")
	k.res.KeptPaths = append(k.res.KeptPaths, rel)
	k.res.Warnings = append(k.res.Warnings, "kept "+rel+" as it is on this computer ("+why+"): the synced version was not written over it")
	return true
}

// Materialise writes the layers into the profile directory. The caller has checked that the
// browser is closed and has made a backup. Everything is validated before the first write.
func Materialise(in ApplyInput) (*ApplyResult, error) {
	res := &ApplyResult{}
	in.warn = func(s string) { res.Warnings = append(res.Warnings, s) }
	in.written, in.placed = new([]string), new(placed)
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
			if _, err := fsutil.SafeRelPortable(rel); err != nil {
				return nil, err
			}
			if unstorableName(rel) {
				res.Warnings = append(res.Warnings, "skipped "+rel+": this system cannot store that file name (it stays in the snapshot for the other computers)")
				continue
			}
			r := in.Pol.ClassifyFile(rel)
			if r.Target == policy.Exclude && policy.BrowserOwnFile(rel) {
				continue
			}
			if r.Target == policy.Exclude && !policy.HardExcluded(rel) {
				res.Unreceived = append(res.Unreceived, rel) // not synced: this computer's own stays
			}
			if r.Target == policy.Exclude {
				res.Warnings = append(res.Warnings, "ignored excluded path in snapshot: "+rel)
				continue
			}
			if prev, dup := owner[rel]; dup {
				return nil, fmt.Errorf("path %s appears in both %s and %s", rel, prev, target)
			}
			if inPasswordManagerStorage(in.ProfileDir, rel) {
				continue // a phase-2 snapshot lists extension storage as plain files; never over a password manager's
			}
			owner[rel] = target
			jobs = append(jobs, job{rel, e, r})
		}
	}
	if skip := dropCaseClashes(owner, res); len(skip) > 0 {
		kept := jobs[:0]
		for _, j := range jobs {
			if !skip[j.rel] {
				kept = append(kept, j)
			}
		}
		jobs = kept
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].rel < jobs[j].rel }) // a failed apply fails the same way again
	// 1. files: the new content is put together side by side, the files are replaced one by one in the order of the names
	todo, dsts := jobs[:0], []string{}
	for _, j := range jobs {
		if k.linked(j.rel) {
			continue
		}
		dst, err := fsutil.ResolveUnder(in.ProfileDir, j.rel)
		if err != nil {
			return nil, err
		}
		if in.Unchanged != nil && j.res.Handler != "extensions" && j.rel != "prefs.js" && !policy.IsSQLiteName(j.rel) && in.Unchanged(j.rel, j.entry) {
			res.Skipped++
			continue
		}
		if k.kept(j.rel) {
			continue
		}
		if in.Same.file(j.rel) {
			res.Skipped++
			continue
		}
		todo, dsts = append(todo, j), append(dsts, dst)
	}
	err := inOrder(len(todo), func(i int) (string, error) {
		if err := os.MkdirAll(filepath.Dir(dsts[i]), 0o700); err != nil {
			return "", err
		}
		tmp, err := prepareEntry(in, dsts[i], todo[i].entry)
		if err != nil {
			err = fmt.Errorf("restore %s: %w", todo[i].rel, err)
		}
		return tmp, err
	}, func(i int, tmp string) error {
		if err := finishEntry(in, tmp, dsts[i], todo[i].rel, todo[i].entry, todo[i].res); err != nil {
			return fmt.Errorf("restore %s: %w", todo[i].rel, err)
		}
		res.Written++
		return nil
	}, func(tmp string) { _ = os.Remove(tmp) })
	if err != nil {
		return nil, err
	}
	// 1b. extensions: XPIs, storage (UUID remap), extensions.json entries
	extUUIDs, err := materialiseExts(in, k)
	if err != nil {
		return nil, err
	}
	// on a case-insensitive file system the walk reports a file with the capitals it already had on disk (Dir/x written
	// into an existing dir/x), which is the file just written: compare lower-cased so it is not deleted as a stray
	var ownerFold map[string]bool
	if caseInsensitiveFS {
		ownerFold = make(map[string]bool, len(owner))
		for p := range owner {
			ownerFold[strings.ToLower(p)] = true
		}
	}
	// 2. files that exist locally in an applied layer but not in the snapshot are removed
	err = Walk(in.ProfileDir, in.Pol, func(rel, abs string, fi fs.FileInfo, r policy.Result) error {
		if _, applied := in.Layers[r.Target]; !applied {
			return nil
		}
		if divertToExt(rel, r) && !legacyExtFiles(in) {
			return nil // extension files are handled per extension id above
		}
		if _, inSnap := owner[rel]; inSnap || rel == "prefs.js" || rel == "places.sqlite" || ownerFold[strings.ToLower(rel)] {
			return nil
		}
		if k.kept(rel) {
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
	// 3. prefs.js
	if !k.kept("prefs.js") {
		if err := writePrefs(in, res, extUUIDs); err != nil {
			return nil, err
		}
	}
	// 4. bookmarks: in a places.sqlite that was just written they are in already
	if m := in.Layers[policy.Common]; in.placed.res != nil {
		res.Bookmarks = in.placed.res
	} else if m != nil && m.Bookmarks != nil && in.Same != nil && in.Same.Bookmarks {
		res.Bookmarks = &places.ApplyResult{}
	} else if m != nil && m.Bookmarks != nil {
		dbPath := filepath.Join(in.ProfileDir, "places.sqlite")
		if k.linked("places.sqlite") {
			res.BookmarksPending = true
		} else if _, err := os.Stat(dbPath); err != nil {
			res.BookmarksPending = true
			res.Warnings = append(res.Warnings, "bookmarks are added after the browser has started once (this profile has no places.sqlite yet)")
		} else if r, err := places.Apply(dbPath, in.bookmarks()); err != nil {
			res.BookmarksPending = true
			res.Warnings = append(res.Warnings, "bookmarks not applied yet, foxsync retries when the browser is closed: "+err.Error())
		} else {
			res.Bookmarks = &r
		}
	} else if in.placed.err != nil {
		res.BookmarksPending = true
		res.Warnings = append(res.Warnings, "bookmarks not applied yet, foxsync retries when the browser is closed: "+in.placed.err.Error())
	}
	return res, flushWritten(in)
}

var flushFile = fsutil.Flush // tests watch it

// flushWritten waits until the restored files are on the disk, before the caller saves that they are what was synced:
// after a power cut an empty one would look like the owner's own change and be sent.
func flushWritten(in ApplyInput) error {
	paths := *in.written
	return inOrder(len(paths), func(i int) (struct{}, error) {
		err := flushFile(paths[i])
		if errors.Is(err, fs.ErrNotExist) {
			err = nil // removed again by the same apply
		}
		return struct{}{}, err
	}, func(int, struct{}) error { return nil }, nil)
}

// ClampFileMode turns the mode a manifest asks for into one that is safe to apply: owner
// read/write always, group/other read only if the entry had it, never group/world-writable,
// never executable and never setuid/setgid/sticky.
func ClampFileMode(m uint32) fs.FileMode {
	if m&0o044 != 0 {
		return 0o644
	}
	return 0o600
}

func writeEntry(in ApplyInput, dst, rel string, e FileEntry, r policy.Result) error {
	tmp, err := prepareEntry(in, dst, e)
	if err != nil {
		return err
	}
	return finishEntry(in, tmp, dst, rel, e, r)
}

// prepareEntry writes the content of the entry to a temporary file next to dst and returns its name.
func prepareEntry(in ApplyInput, dst string, e FileEntry) (name string, err error) {
	tmp, err := os.CreateTemp(filepath.Dir(dst), policy.TempPrefix)
	if err != nil {
		return "", err
	}
	defer func() {
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	var total int64
	if err := EachBlob(e.Chunks, in.Blob, func(b []byte) error {
		total += int64(len(b))
		_, err := tmp.Write(b)
		return err
	}); err != nil {
		return "", err
	}
	if total != e.Size {
		return "", fmt.Errorf("size mismatch (%d != %d)", total, e.Size)
	}
	return tmp.Name(), nil
}

// finishEntry puts the prepared file in the place of dst, with what this computer keeps of its own.
func finishEntry(in ApplyInput, tmpName, dst, rel string, e FileEntry, r policy.Result) error {
	defer func() { _ = os.Remove(tmpName) }()
	if r.Handler == "extensions" && strings.HasSuffix(rel, ".json") {
		b, err := os.ReadFile(tmpName)
		if err != nil {
			return err
		}
		b = untokenisePaths(b, in.ProfileDir)
		if err := os.WriteFile(tmpName, b, 0o600); err != nil {
			return err
		}
	}
	if OwnedFile(rel) { // DESIGN section 78
		if own, err := fsutil.ReadIfThere(dst); err != nil {
			return err
		} else if own != nil {
			b, err := os.ReadFile(tmpName)
			if err != nil {
				return err
			}
			if err := os.WriteFile(tmpName, keepOwnFile(rel, own, b), 0o600); err != nil {
				return err
			}
		}
	}
	if err := os.Chmod(tmpName, ClampFileMode(e.Mode)); err != nil {
		return err
	}
	mt := timeUnix(e.MTime)
	if err := os.Chtimes(tmpName, mt, mt); err != nil {
		return err
	}
	if rel == "places.sqlite" && in.placed != nil {
		// the bookmarks go in before the file takes the old one's place (DESIGN section 82): an apply that stops half-way
		// must not leave a file without them, which the next push would read as deletions
		if t := in.bookmarks(); t != nil {
			r, err := places.Apply(tmpName, t)
			if err == nil {
				in.placed.res = &r
			} else if in.placed.err = err; in.BookmarksLate != nil {
				in.BookmarksLate()
			}
		} else if _, err := places.RepairCounts(tmpName); err != nil && in.warn != nil {
			in.warn("the bookmark counts of places.sqlite could not be checked: " + err.Error())
		}
	}
	if rel == "permissions.sqlite" {
		if err := places.KeepOwnPerms(dst, tmpName); err != nil && in.warn != nil { // DESIGN section 73
			in.warn("this computer's own site permissions (add-on pages, timed ones) could not be kept: " + err.Error())
		}
	}
	if policy.IsSQLiteName(rel) {
		for _, side := range []string{"-wal", "-shm", "-journal"} {
			_ = os.Remove(dst + side)
		}
	}
	if err := fsutil.Rename(tmpName, dst); err != nil {
		return err
	}
	if in.written != nil {
		*in.written = append(*in.written, dst)
	}
	return nil
}

func writePrefs(in ApplyInput, res *ApplyResult, uuids map[string]string) error {
	if in.Layers[policy.Common] == nil && in.Layers[policy.Native] == nil {
		return nil
	}
	path := filepath.Join(in.ProfileDir, "prefs.js")
	merged := prefs.Map{}
	mode := fs.FileMode(0o600)
	var old prefs.Map
	if b, err := fsutil.ReadIfThere(path); err != nil {
		return err
	} else if b != nil {
		old, _, _ = prefs.Parse(b)
		for name, v := range old {
			t := in.Pol.ClassifyPref(name)
			if _, applied := in.Layers[t]; t == policy.Exclude || !applied {
				merged[name] = v // device-local or layer not being applied: keep
			}
		}
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
	}
	for _, m := range in.Layers {
		for name, v := range m.Prefs {
			if _, has := merged[name]; policy.SeedPref(name) {
				if !has {
					merged[name] = v // only a profile without one takes it (DESIGN section 72)
				}
				continue
			}
			t := in.Pol.ClassifyPref(name)
			if t == policy.Exclude {
				continue
			}
			if own, has := old[name]; has {
				v = keepOwnPref(name, own, v)
			}
			merged[name] = v
		}
	}
	if uuids != nil {
		if b, err := json.Marshal(uuids); err == nil {
			merged["extensions.webextensions.uuids"] = string(b)
		}
	}
	return writeIfOther(path, prefs.Serialise(merged), mode)
}

func writeIfOther(path string, b []byte, mode fs.FileMode) error {
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, b) {
		return nil
	}
	return fsutil.WriteFileAtomic(path, b, mode)
}

// legacyExtFiles: a layer written by the phase-2 agent carries extensions.json as a plain file.
func legacyExtFiles(in ApplyInput) bool {
	for _, m := range in.Layers {
		if _, ok := m.Files["extensions.json"]; ok {
			return true
		}
	}
	return false
}

// LocalUUIDs reads the extension id -> UUID map of a profile (extensions.webextensions.uuids).
func LocalUUIDs(profileDir string) map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(filepath.Join(profileDir, "prefs.js"))
	if err != nil {
		return out
	}
	m, _, _ := prefs.Parse(b)
	if raw, ok := m["extensions.webextensions.uuids"].(string); ok {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func storageDirs(profileDir, uuid string) []string {
	if fsutil.LinkAt(profileDir, "storage/default") != "" {
		return nil // what is behind a link is never removed
	}
	base := filepath.Join(profileDir, "storage", "default")
	ents, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []string
	pre := "moz-extension+++" + uuid
	for _, de := range ents {
		n := de.Name()
		if de.IsDir() && (n == pre || strings.HasPrefix(n, pre+"^")) {
			out = append(out, filepath.Join(base, n))
		}
	}
	return out
}

// materialiseExts writes the extension records of the applied layers. It returns the updated
// id -> UUID map when it changed (to be stored in prefs.js), else nil.
func materialiseExts(in ApplyInput, k *keeper) (map[string]string, error) {
	// an extension list that stays as it is cannot take or lose entries, so no extension is touched
	if legacyExtFiles(in) || k.kept("extensions.json") {
		return nil, nil
	}
	res := k.res
	desired := map[string]*ExtRecord{}
	anyLayer := false
	var schema int
	for _, m := range in.Layers {
		anyLayer = true
		for id, r := range m.Extensions {
			desired[id] = r
		}
		if m.ExtSchema > schema {
			schema = m.ExtSchema
		}
	}
	if !anyLayer {
		return nil, nil
	}
	uuids := LocalUUIDs(in.ProfileDir)
	changed := false
	ids := make([]string, 0, len(desired))
	for id := range desired {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	keptExt := map[string]bool{} // the package stays, so the whole extension stays as it is
	behind := map[string]bool{}  // and these have a link for a package: no entry is added for one that is not there
	for _, id := range ids {
		r := desired[id]
		if k.kept("extensions/" + id + ".xpi") {
			keptExt[id] = true
			behind[id] = k.linked("extensions/" + id + ".xpi")
			continue
		}
		if xpi := "extensions/" + id + ".xpi"; r.XPI != nil && in.Same.file(xpi) {
			res.Skipped++
		} else if r.XPI != nil {
			dst, err := fsutil.ResolveUnder(in.ProfileDir, "extensions/"+id+".xpi")
			if err != nil {
				return nil, err
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return nil, err
			}
			if err := writeEntry(in, dst, "extensions/"+id+".xpi", *r.XPI, policy.Result{}); err != nil {
				return nil, fmt.Errorf("extension %s: %w", id, err)
			}
			res.Written++
		}
		var rules FileEntry
		hasRules := false
		for _, m := range in.Layers {
			// the layer that holds the add-on's record decides
			if e, ok := m.Files[dnrRel(id)]; ok && ValidExtID(id) && m.Extensions[id] != nil {
				rules, hasRules = e, true
			}
		}
		// a record without storage files leaves the local storage folder completely alone
		if len(r.Storage) == 0 && !hasRules || policy.IsPasswordManager(id) {
			continue
		}
		u := uuids[id]
		if !uuidRE.MatchString(u) {
			if k.kept("prefs.js") {
				// no new storage id can be recorded, so this extension's storage was not received
				res.KeptPaths = append(res.KeptPaths, "extensions/"+id+".xpi")
				continue
			}
			u = newUUID() // the UUID is per profile: look up the local one or allocate
			uuids[id] = u
			changed = true
		}
		if hasRules {
			if err := applyRules(in, k, id, rules, u); err != nil {
				return nil, fmt.Errorf("extension %s rules: %w", id, err)
			}
		}
		if len(r.Storage) == 0 {
			continue
		}
		written := map[string]bool{}
		keys := make([]string, 0, len(r.Storage))
		for k := range r.Storage {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		databases := map[string][]idbPart{} // unit -> files, written together (idbunit.go)
		behindUnit := map[string]bool{}     // a database with a part behind a link stays whole as it is
		path := func(key string) (full, rel string, err error) {
			attrs, rel, err := SplitStorageKey(key)
			return "storage/default/moz-extension+++" + u + attrs + "/" + rel, rel, err
		}
		for _, key := range keys {
			if full, _, err := path(key); err == nil && strings.Contains(StorageUnit(key), "|idb/") && fsutil.LinkAt(in.ProfileDir, full) != "" {
				behindUnit[StorageUnit(key)] = true
			}
		}
		for _, key := range keys {
			full, rel, err := path(key)
			if err != nil {
				return nil, err
			}
			if policy.LocalExtStorage(rel) || policy.TempName(rel) {
				continue // an older snapshot: this computer's own stays
			}
			if in.Pol.ExtDBRule(id, rel) != nil {
				continue // PF-3: a cache the policy excludes (an older snapshot may still carry it); the extension rebuilds it
			}
			if k.linked(full) {
				continue
			}
			if behindUnit[StorageUnit(key)] {
				k.res.KeptPaths = append(k.res.KeptPaths, full)
				continue
			}
			dst, err := fsutil.ResolveUnder(in.ProfileDir, full)
			if err != nil {
				return nil, err
			}
			if k.kept(full) {
				written[dst] = true
				continue
			}
			if in.Same.file(full) {
				written[dst] = true
				res.Skipped++
				continue
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return nil, err
			}
			if isOriginMeta(rel) && metaIsFor(dst, u) {
				written[dst] = true // this profile's own is right, and holds its own access times
				continue
			}
			if unit := StorageUnit(key); strings.Contains(unit, "|idb/") {
				databases[unit] = append(databases[unit], idbPart{key, full, dst, r.Storage[key]})
				written[dst] = true
				continue
			}
			if err := writeEntry(in, dst, rel, r.Storage[key], policy.Result{}); err != nil {
				return nil, fmt.Errorf("extension %s storage: %w", id, err)
			}
			written[dst] = true
			res.Written++
		}
		held := maps.Clone(behindUnit) // and databases in a newer form: they stay as they are, not received (DESIGN section 77)
		for _, unit := range slices.Sorted(maps.Keys(databases)) {
			parts := databases[unit]
			isHeld, err := writeIDB(in, parts)
			if err != nil {
				return nil, fmt.Errorf("extension %s storage: %w", id, err)
			}
			if isHeld == nil {
				res.Written += len(parts)
				continue
			}
			held[unit] = true
			isHeld.ID, isHeld.Name, isHeld.Unit = id, addonName(id, r), unit
			res.Held = append(res.Held, *isHeld)
		}
		// files of this extension's storage that the snapshot does not have go away
		for _, d := range storageDirs(in.ProfileDir, u) {
			_ = filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
				if err == nil && de.Type().IsRegular() && !written[p] && !isOriginMeta(de.Name()) && !policy.TempName(de.Name()) && !isLocalExtStorage(d, p) { // (Firefox's own note about the folder stays with it)
					if pr, rerr := filepath.Rel(in.ProfileDir, p); rerr == nil {
						if extStorageExcluded(in.Pol, map[string]string{strings.ToLower(u): id}, filepath.ToSlash(pr)) != nil {
							return nil // excluded caches are local-only: keep them, never treat their absence from the snapshot as a deletion
						}
						if in.Same.file(filepath.ToSlash(pr)) || k.kept(filepath.ToSlash(pr)) {
							return nil // (the log of a database that stays is part of it)
						}
						if below, err := filepath.Rel(d, p); err == nil {
							_, attrs, _ := strings.Cut(filepath.Base(d), "^")
							if attrs != "" {
								attrs = "^" + attrs
							}
							if held[StorageUnit(attrs+"|"+filepath.ToSlash(below))] {
								return nil
							}
						}
					}
					if os.Remove(p) == nil {
						res.Deleted++
					}
				}
				return nil
			})
		}
	}

	_, warns := RepairExtStorage(in.ProfileDir) // the files just written carry another computer's UUID, or the neutral one
	res.Warnings = append(res.Warnings, warns...)

	// extensions.json: local entries
	ejPath := filepath.Join(in.ProfileDir, "extensions.json")
	doc := map[string]json.RawMessage{}
	var addons []map[string]json.RawMessage
	if b, err := fsutil.ReadIfThere(ejPath); err != nil {
		return nil, err
	} else if b != nil {
		if json.Unmarshal(b, &doc) == nil {
			_ = json.Unmarshal(doc["addons"], &addons)
		} else {
			doc = map[string]json.RawMessage{}
		}
	}
	var kept []map[string]json.RawMessage
	removed := false
	local := map[string]bool{} // kept extensions that already have their local entry
	for _, a := range addons {
		var id, loc string
		_ = json.Unmarshal(a["id"], &id)
		_ = json.Unmarshal(a["location"], &loc)
		if loc != "app-profile" || id == "" {
			kept = append(kept, a) // built-in / system: device-local
			continue
		}
		if keptExt[id] {
			local[id] = true
			kept = append(kept, a) // the entry of the package that stays
			continue
		}
		if _, ok := desired[id]; ok {
			continue // replaced below
		}
		if !ValidExtID(id) {
			kept = append(kept, a) // never build a path from an unvetted id
			continue
		}
		xpi, err := fsutil.ResolveUnder(in.ProfileDir, "extensions/"+id+".xpi")
		if err != nil {
			kept = append(kept, a)
			continue
		}
		if k.kept("extensions/" + id + ".xpi") {
			kept = append(kept, a) // removed elsewhere, but this package exists nowhere else
			continue
		}
		if _, ok := in.Layers[ExtTarget(in.Pol, id, xpi, in.Platform)]; !ok {
			kept = append(kept, a) // belongs to a layer that is not being applied
			continue
		}
		_ = os.Remove(xpi)
		// the data of a removed password manager stays: it is this computer's only copy of its sign-in
		if u := uuids[id]; u != "" && !policy.IsPasswordManager(id) {
			for _, d := range storageDirs(in.ProfileDir, u) {
				removeStorage(k, d)
			}
			// its blocking rules leave with it (they are in the backup)
			if uuidRE.MatchString(u) && !k.kept(dnrRel(u)) {
				_ = os.Remove(filepath.Join(in.ProfileDir, filepath.FromSlash(dnrRel(u))))
			}
		}
		removed = true
		res.Deleted++
	}
	addedAny := false
	for _, id := range ids {
		if desired[id].Entry == nil || local[id] || behind[id] {
			continue
		}
		e := map[string]json.RawMessage{}
		for k, v := range desired[id].Entry {
			e[k] = json.RawMessage(untokenisePaths(v, in.ProfileDir))
		}
		kept = append(kept, e)
		addedAny = true
	}
	if addedAny || removed {
		if _, ok := doc["schemaVersion"]; !ok {
			if schema == 0 {
				schema = 37
			}
			doc["schemaVersion"], _ = json.Marshal(schema)
		}
		doc["addons"], _ = json.Marshal(kept)
		b, err := json.Marshal(doc)
		if err != nil {
			return nil, err
		}
		if err := writeIfOther(ejPath, b, 0o644); err != nil {
			return nil, err
		}
	}
	if changed {
		return uuids, nil
	}
	return nil, nil
}

// removeStorage removes the storage folder of a removed extension, but not the files in it that stay.
func removeStorage(k *keeper, dir string) {
	stays := false
	_ = filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return nil
		}
		if !de.Type().IsRegular() {
			stays = true // a link is the owner's, and so is the folder that holds it
			return nil
		}
		if rel, rerr := filepath.Rel(k.in.ProfileDir, p); rerr == nil && k.kept(filepath.ToSlash(rel)) {
			stays = true
		} else {
			_ = os.Remove(p)
		}
		return nil
	})
	if !stays {
		_ = os.RemoveAll(dir)
	}
}

// caseInsensitiveFS: Windows treats README and readme as one file. A snapshot made on Linux can hold both.
var caseInsensitiveFS = runtime.GOOS == "windows"

// windowsNames: file names Windows cannot store (a:b, CON, a trailing dot) are skipped on apply and carried on push.
var windowsNames = runtime.GOOS == "windows"

// unstorableName reports whether rel has a component this system cannot store as a normal file.
func unstorableName(rel string) bool {
	if !windowsNames {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if fsutil.WindowsUnsafeName(part) {
			return true
		}
	}
	return false
}

// CarryUnstorable keeps in man the base files this computer could not have written: names this system cannot store,
// and on a case-insensitive file system the second of two paths that differ only by capitals. Apply skipped them, so
// their absence here is not a delete; without this a push from Windows would remove them on every other computer.
func CarryUnstorable(man, base *Manifest) {
	if base == nil || (!windowsNames && !caseInsensitiveFS) {
		return
	}
	// a case clash counts only when the base itself held both spellings and this side kept the other one (a rename that
	// only changes capitals, README -> Readme, is a real change and is not carried)
	clash := map[string]bool{}
	if caseInsensitiveFS {
		byLower := map[string][]string{}
		for p := range base.Files {
			byLower[strings.ToLower(p)] = append(byLower[strings.ToLower(p)], p)
		}
		for _, ps := range byLower {
			if len(ps) < 2 {
				continue
			}
			for _, p := range ps {
				for _, q := range ps {
					if _, kept := man.Files[q]; q != p && kept {
						clash[p] = true
					}
				}
			}
		}
	}
	for p, be := range base.Files {
		if _, ok := man.Files[p]; ok {
			continue
		}
		if unstorableName(p) || clash[p] {
			man.Files[p] = be
		}
	}
}

// dropCaseClashes finds paths in owner that differ only by capitals. The first in path order is kept (the same choice on
// every run), the others are returned as the set to skip, removed from owner, and warned about: writing both would
// silently overwrite one with the other. Does nothing on a case-sensitive file system.
func dropCaseClashes(owner map[string]string, res *ApplyResult) map[string]bool {
	if !caseInsensitiveFS {
		return nil
	}
	paths := make([]string, 0, len(owner))
	for p := range owner {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	kept := map[string]string{}
	var skip map[string]bool
	for _, p := range paths {
		k := strings.ToLower(p)
		if first, clash := kept[k]; clash {
			res.Warnings = append(res.Warnings, fmt.Sprintf("skipped %s: it differs only by capitals from %s, and this file system treats them as one file", p, first))
			delete(owner, p)
			if skip == nil {
				skip = map[string]bool{}
			}
			skip[p] = true
			continue
		}
		kept[k] = p
	}
	return skip
}
