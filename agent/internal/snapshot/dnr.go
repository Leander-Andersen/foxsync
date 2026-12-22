package snapshot

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"foxsync/internal/fsutil"
	"foxsync/internal/policy"
)

// Firefox keeps an add-on's dynamic blocking rules (declarativeNetRequest) in extension-dnr/<uuid>.json.lz4, named by
// the add-on's UUID of this profile. A snapshot names the file by the add-on's id instead (DESIGN section 70). Versions
// up to 0.11.0-b.7 ignore such an entry and carry it on, as they do every extension-dnr/ entry.
const dnrDir, dnrExt = "extension-dnr/", ".json.lz4"

func dnrRel(name string) string { return dnrDir + name + dnrExt }

// stageRules adds the rules of every synced add-on to its layer, under the add-on's id.
func (s *Staged) stageRules(profileDir string, uuids map[string]string) error {
	ids := make([]string, 0, len(s.Exts))
	for id := range s.Exts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for i, id := range ids {
		if !uuidRE.MatchString(uuids[id]) || !ValidExtID(id) || policy.IsPasswordManager(id) {
			continue
		}
		src := filepath.Join(profileDir, filepath.FromSlash(dnrRel(uuids[id])))
		fi, err := os.Lstat(src)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxFileSize() {
			continue // none here: the base's entry is carried (CarryDeferred)
		}
		dst := filepath.Join(s.Dir, "rules-"+strconv.Itoa(i))
		if err := copyFile(src, dst); err != nil {
			s.Deferred = append(s.Deferred, DeferredFile{Rel: dnrRel(uuids[id]), Target: s.Exts[id].Target, Reason: oneLineReason(err)})
			continue
		}
		st, err := os.Stat(dst)
		if err != nil {
			return err
		}
		sf := &StagedFile{StagePath: dst, Mode: fi.Mode().Perm(), MTime: fi.ModTime().Unix(), Size: st.Size(), Target: s.Exts[id].Target}
		s.Files[dnrRel(id)], s.byRel[dnrRel(id)] = sf, sf
	}
	return nil
}

// applyRules writes the synced rules of add-on id, whose UUID in this profile is uuid. It reports whether it did.
func applyRules(in ApplyInput, k *keeper, id string, e FileEntry, uuid string) (bool, error) {
	rel := dnrRel(uuid)
	dst, err := fsutil.ResolveUnder(in.ProfileDir, rel)
	if err != nil {
		return false, err
	}
	if k.kept(rel) {
		return false, nil
	}
	want := new(bytes.Buffer)
	for _, c := range e.Chunks {
		b, err := in.Blob(c)
		if err != nil {
			return false, err
		}
		want.Write(b)
	}
	if have, err := os.ReadFile(dst); err == nil && bytes.Equal(have, want.Bytes()) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return false, err
	}
	if err := writeEntry(in, dst, rel, e, policy.Result{}); err != nil {
		return false, err
	}
	return true, nil
}

// invalidateCaches makes Firefox drop its startup cache at the next start, as "Clear startup cache" in about:support
// does: it remembers there that an add-on has no rules, and would not look for the file.
func invalidateCaches(profileDir string) error {
	p := filepath.Join(profileDir, "compatibility.ini")
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // the profile never ran: nothing is cached
		}
		return err
	}
	if bytes.Contains(b, []byte("InvalidateCaches=1")) {
		return nil
	}
	return fsutil.WriteFileAtomic(p, append(bytes.TrimRight(b, "\r\n"), []byte("\nInvalidateCaches=1\n")...), fs.FileMode(0o600))
}
