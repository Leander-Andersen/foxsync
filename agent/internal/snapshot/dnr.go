package snapshot

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/policy"
)

// Firefox keeps an add-on's dynamic blocking rules (declarativeNetRequest) in extension-dnr/<uuid>.json.lz4, named by
// the add-on's UUID of this profile. A snapshot names the file by the add-on's id instead (DESIGN section 70). Versions
// up to 0.11.0-b.7 ignore such an entry and carry it on, as they do every extension-dnr/ entry.
const dnrDir, dnrExt = "extension-dnr/", ".json.lz4"

// Limits for rules taken from a snapshot.
const maxRulesFile, maxRulesJSON = 16 << 20, 64 << 20

func dnrRel(name string) string { return dnrDir + name + dnrExt }

// RulesID is the add-on id of a snapshot path that holds rules. ok is false for every other path, also for the entries
// named by a UUID that versions up to 0.11.0-b.6 uploaded.
func RulesID(rel string) (id string, ok bool) {
	name, ok := strings.CutPrefix(rel, dnrDir)
	if !ok {
		return "", false
	}
	name, ok = strings.CutSuffix(name, dnrExt)
	// an add-on's id is like an email address or a UUID in braces
	return name, ok && (strings.Contains(name, "@") || strings.HasPrefix(name, "{")) && ValidExtID(name)
}

// stageRules adds the rules of every synced add-on to its layer, under the add-on's id. Every file of the folder is
// noted in the file index, so a change of only the rules is seen.
func (s *Staged) stageRules(profileDir string, uuids map[string]string) error {
	ents, _ := os.ReadDir(filepath.Join(profileDir, "extension-dnr"))
	for _, de := range ents {
		if fi, err := de.Info(); err == nil && fi.Mode().IsRegular() && strings.HasSuffix(de.Name(), dnrExt) {
			sig, ok := fileSig(filepath.Join(profileDir, "extension-dnr", de.Name()), fi)
			s.rec[dnrDir+de.Name()] = &IndexEntry{Sig: sig, Unsafe: !ok || racy(fi, s.started)}
		}
	}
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
		if fsutil.LinkAt(profileDir, dnrRel(uuids[id])) != "" {
			if err := s.skipLink(dnrRel(id), s.Exts[id].Target); err != nil {
				return err
			}
			continue
		}
		fi, err := os.Lstat(src)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxRulesFile {
			continue // none here: the base's entry is carried (CarryDeferred)
		}
		dst := filepath.Join(s.Dir, "rules-"+strconv.Itoa(i))
		if fi, err = copySteady(src, dst, fi); err != nil {
			s.Deferred = append(s.Deferred, DeferredFile{Rel: dnrRel(id), Target: s.Exts[id].Target, Reason: oneLineReason(err)})
			continue
		}
		st, err := os.Stat(dst)
		if err != nil {
			return err
		}
		s.Files[dnrRel(id)] = &StagedFile{StagePath: dst, Mode: fi.Mode().Perm(), MTime: fi.ModTime().Unix(), Size: st.Size(), Target: s.Exts[id].Target}
	}
	return nil
}

// carryRules keeps in man the extension-dnr/ entries of the base that the staging has no newer version of. An entry
// named by an add-on's id leaves with the add-on.
func (s *Staged) carryRules(man, base *Manifest) {
	for rel, e := range base.Files {
		if !strings.HasPrefix(rel, dnrDir) {
			continue
		}
		if _, have := man.Files[rel]; have {
			continue
		}
		if id, ok := RulesID(rel); ok && man.Extensions[id] == nil {
			continue
		}
		man.Files[rel] = e
	}
}

// applyRules writes the synced rules of add-on id, whose UUID in this profile is uuid. Rules that cannot be written
// (not what Firefox reads, or its startup cache cannot be dropped) are a warning and count as never received, so a
// later apply tries again.
func applyRules(in ApplyInput, k *keeper, id string, e FileEntry, uuid string) error {
	rel := dnrRel(uuid)
	if k.linked(rel) {
		k.res.KeptPaths = append(k.res.KeptPaths, dnrRel(id))
		return nil
	}
	dst, err := fsutil.ResolveUnder(in.ProfileDir, rel)
	if err != nil {
		return err
	}
	if k.kept(rel) {
		k.res.KeptPaths = append(k.res.KeptPaths, dnrRel(id))
		return nil
	}
	skip := func(why string) error {
		k.res.KeptPaths = append(k.res.KeptPaths, dnrRel(id))
		k.res.Warnings = append(k.res.Warnings, "the synced blocking rules of "+id+" were not written: "+why)
		return nil
	}
	if e.Size > maxRulesFile {
		return skip("they are too large")
	}
	want := new(bytes.Buffer)
	for _, c := range e.Chunks {
		b, err := in.Blob(c)
		if err != nil {
			return err
		}
		want.Write(b)
	}
	if have, err := os.ReadFile(dst); err == nil && bytes.Equal(have, want.Bytes()) {
		return nil
	}
	if err := checkRules(want.Bytes()); err != nil {
		return skip(err.Error())
	}
	// first the flag: rules written without it may never be read, and the next apply would see nothing to do
	if err := invalidateCaches(in.ProfileDir); err != nil {
		return skip(oneLineReason(err))
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if err := writeEntry(in, dst, rel, e, policy.Result{}); err != nil {
		return err
	}
	k.res.Written++
	return nil
}

// checkRules says whether b is a rule store Firefox accepts: mozLz4, JSON with its two lists of the right kind.
func checkRules(b []byte) error {
	bad := errors.New("they are not in the form Firefox reads")
	rest, ok := bytes.CutPrefix(b, []byte("mozLz40\x00"))
	if !ok || len(rest) < 4 {
		return bad
	}
	size := int(binary.LittleEndian.Uint32(rest))
	if size > maxRulesJSON {
		return bad
	}
	raw, ok := lz4Block(rest[4:], size)
	var doc struct {
		Static  *[]json.RawMessage `json:"staticRulesets"`
		Dynamic []json.RawMessage  `json:"dynamicRuleset"`
	}
	if !ok || json.Unmarshal(raw, &doc) != nil || doc.Static == nil {
		return bad
	}
	return nil
}

// lz4Block decodes one LZ4 block of exactly size bytes.
func lz4Block(src []byte, size int) ([]byte, bool) {
	out := make([]byte, 0, min(size, 1<<20))
	i := 0
	length := func(n int) int {
		for more := n == 15; more && i < len(src); i++ {
			n += int(src[i])
			more = src[i] == 255
		}
		return n
	}
	for i < len(src) {
		token := int(src[i])
		i++
		lit := length(token >> 4)
		if lit > len(src)-i || lit > size-len(out) {
			return nil, false
		}
		out = append(out, src[i:i+lit]...)
		i += lit
		if i == len(src) {
			break
		}
		if i+2 > len(src) {
			return nil, false
		}
		off := int(src[i]) | int(src[i+1])<<8
		i += 2
		n := length(token&15) + 4
		if off == 0 || off > len(out) || n > size-len(out) {
			return nil, false
		}
		for ; n > 0; n-- {
			out = append(out, out[len(out)-off])
		}
	}
	return out, len(out) == size
}

// invalidateCaches makes Firefox drop its startup cache at the next start, as "Clear startup cache" in about:support
// does: it remembers there that an add-on has no rules, and would not look for the file.
func invalidateCaches(profileDir string) error {
	p := filepath.Join(profileDir, "compatibility.ini")
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // the profile never ran: nothing is cached
		}
		return err
	}
	if bytes.Contains(b, []byte("InvalidateCaches=1")) {
		return nil
	}
	return fsutil.WriteFileAtomic(p, append(bytes.TrimRight(b, "\r\n"), []byte("\nInvalidateCaches=1\n")...), 0o600)
}
