// Package snapshot turns a local profile directory into per-layer manifests plus the content
// chunks they reference (and the reverse, in Materialise).
//
// Layout of a layer manifest (DESIGN section 3), JSON then age(zstd()) as a blob:
//
//	{"v":2,"layer":"common","profile_id":"...","parent":"...","gen":7,"created_at":1700000000,"prefs":{...},...}
//
// Version 2 (0.8.0, DESIGN section 31) puts the manifest's own identity inside the encryption: the synced profile and layer
// it belongs to, its parent snapshot and a generation counter (max of the parents' generations + 1, 1 for the first), so a
// server that swaps manifests between profiles or layers, or serves an old snapshot as the head, is caught. Version 1
// manifests (no identity) stay readable until a version 2 one was seen for the same (profile, layer).
//
// Extensions are per-extension-id records (the extensions.json entry, the XPI and the extension's
// storage), never per profile-local UUID: the UUID is remapped when a layer is materialised.
// Conflicts is the merge engine's audit trail (what lost a both-changed merge).
package snapshot

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/prefs"
)

// ManifestVersion is the version writers produce; ParseManifest also reads MinManifestVersion.
//
// Version 3 (0.11.0, DESIGN section 53) is written only for layers of the Chromium family (Fam is "chromium"): an agent
// that does not know the family refuses it as an unsupported version instead of writing Chromium files into a
// Firefox profile.
const (
	ManifestVersion          = 2
	ManifestVersionChrome    = 3
	ManifestVersionChromeAll = 4
	MinManifestVersion       = 1
	FamChromium              = "chromium"
)

// Version 4 (0.14.0, DESIGN section 118) is what a Chromium layer is written as since settings travel by a block list:
// an agent with the earlier short list refuses it, so it cannot take the settings it does not know for removed ones.
// Version 3 is still read.
//
// VersionFor is the manifest version a writer produces for a layer of the given browser family ("" = Firefox family).
func VersionFor(fam string) int {
	if fam == FamChromium {
		return ManifestVersionChromeAll
	}
	return ManifestVersion
}

type FileEntry struct {
	Mode   uint32   `json:"mode"`
	MTime  int64    `json:"mtime"` // unix seconds
	Size   int64    `json:"size"`
	Chunks []string `json:"chunks"`
}

// MarshalJSON writes the chunks of an empty file always as [], never as null: an entry can come by either way, and the
// text of a manifest decides whether anything changed.
func (e FileEntry) MarshalJSON() ([]byte, error) {
	type plain FileEntry
	if e.Chunks == nil {
		e.Chunks = []string{}
	}
	return json.Marshal(plain(e))
}

// ExtRecord is one extension, keyed by extension id in Manifest.Extensions.
type ExtRecord struct {
	// Entry is the add-on object of extensions.json (the profile path is a ${FOXSYNC_PROFILE} token).
	Entry map[string]json.RawMessage `json:"entry,omitempty"`
	// XPI is extensions/<id>.xpi.
	XPI *FileEntry `json:"xpi,omitempty"`
	// Storage holds the extension's storage/default/moz-extension+++<uuid><attrs>/ files, keyed
	// "<attrs>|<path below the origin dir>" ("^userContextId=1|idb/x.sqlite", "|storage.js").
	Storage map[string]FileEntry `json:"storage,omitempty"`
}

// ConflictEntry records a both-changed merge decision. Other is the losing side's value (JSON null
// = it was deleted there); for file-like kinds it is a FileEntry, whose chunks stay referenced.
type ConflictEntry struct {
	Kind  string          `json:"kind"` // pref | bookmark | extension | keyed-json | file | history | look
	Key   string          `json:"key"`
	Kept  string          `json:"kept"` // local | remote
	Other json.RawMessage `json:"other"`
	At    int64           `json:"at"` // unix seconds of the merge
	// Added in 0.11.0 (older agents ignore the fields and keep the entry as a plain conflict).
	// Auto: the merge decided this by its rule for the kind (Rule says which) and nothing needs the owner; the entry
	// stays in the list so the decision is visible and can be swapped. KeptAt/OtherAt: when the kept and the other
	// value were changed (unix seconds, 0 = unknown).
	Auto    bool   `json:"auto,omitempty"`
	Rule    string `json:"rule,omitempty"`
	KeptAt  int64  `json:"kept_at,omitempty"`
	OtherAt int64  `json:"other_at,omitempty"`
	// Parts: the parts of the value both sides changed (a bookmark: parent, title, url, type; a look: icon, theme).
	// Swapping puts back only these from Other; empty = the whole value.
	Parts []string `json:"parts,omitempty"`
	// Unit: the other side's whole storage unit (an IndexedDB database with its blob files; the Cache storage; the
	// localStorage), by storage path. Swapping replaces the unit with exactly these: swapping only the files that
	// differed left the winner's extra blobs beside the other database. One entry per unit of a merge carries it.
	Unit map[string]FileEntry `json:"unit,omitempty"`
	// Resolved (unix seconds) marks a decision the owner made ("Keep current" / "Use other side"): the entry moves to
	// Manifest.Decided, so a computer that still holds the losing value cannot record the same conflict again
	// (DESIGN section 55). ResolvedAction is "keep_current" or "keep_other"; ResolvedBy the device id.
	Resolved       int64  `json:"resolved,omitempty"`
	ResolvedAction string `json:"resolved_action,omitempty"`
	ResolvedBy     string `json:"resolved_by,omitempty"`
	// ResolvedGen is the generation of the snapshot that carries the decision: a base of that generation or later has
	// seen it. Nth tells the deletions of one key apart, which have no value to do it (DESIGN section 55.7): 0 is the
	// first one. Older agents drop both and treat every deletion of a key as the same one, as they did before.
	ResolvedGen int64 `json:"resolved_gen,omitempty"`
	Nth         int   `json:"nth,omitempty"`
}

// Decided says the owner already resolved this entry; it only remembers the losing value.
func (c ConflictEntry) Decided() bool { return c.Resolved > 0 }

type Manifest struct {
	V     int    `json:"v"`
	Layer string `json:"layer"`
	// Version 2 identity (all four are set by the writer right before upload; see Manifest.Stamp).
	ProfileID  string                `json:"profile_id,omitempty"`
	Parent     string                `json:"parent,omitempty"` // snapshot id this one was committed on ("" = the first)
	Gen        int64                 `json:"gen,omitempty"`    // max(parent gens, highest gen the writer ever saw) + 1
	CreatedAt  int64                 `json:"created_at,omitempty"`
	Prefs      map[string]any        `json:"prefs,omitempty"`
	Bookmarks  *places.Tree          `json:"bookmarks,omitempty"`
	Extensions map[string]*ExtRecord `json:"extensions,omitempty"`
	ExtSchema  int                   `json:"ext_schema,omitempty"` // extensions.json schemaVersion
	Files      map[string]FileEntry  `json:"files"`
	Conflicts  []ConflictEntry       `json:"conflicts,omitempty"`
	// Decided holds the entries the owner resolved (they carry Resolved...). They live in a field of their own, which
	// agents before 0.11.0 drop entirely: if they sat in Conflicts, an old agent that re-writes the list would decode them
	// without the marker and open them again (DESIGN section 55). Not an open conflict anywhere: no list or count reads it.
	Decided []ConflictEntry `json:"decided,omitempty"`
	// ChangedAt: when the computer that built this manifest last changed the files the merge rules of a kind live in
	// ("pref", "extension", "look": the browser's last write, unix seconds). A merge compares it with the same value
	// of the other side to find the newest change (DESIGN section 50). Not part of the content (see Canonical); older
	// agents ignore it, and a manifest without it is dated by its commit time.
	ChangedAt map[string]int64 `json:"changed_at,omitempty"`
	Look      *Look            `json:"look,omitempty"` // common layer only (section 45)
	// Fam is the browser family the layer belongs to; empty = the Firefox family. "chromium" layers hold a Chromium-family
	// profile: Prefs maps a dotted setting name to the JSON text of its value, Bookmarks is the tree of the Bookmarks file
	// (DESIGN section 53).
	Fam    string `json:"fam,omitempty"`
	frozen frozen // password manager entries this agent only passes on
	// SkipPref, set on a manifest staged here, names the prefs this computer's policy does not sync: a push or merge
	// with it drops them and the conflict entries about them (DESIGN section 69). Never serialised.
	SkipPref func(name string) bool `json:"-"`
	// SkipFile is the same for files (DESIGN section 72).
	SkipFile func(rel string) bool `json:"-"`
}

var extIDRE = regexp.MustCompile(`^[A-Za-z0-9@._{}+=-]{1,200}$`)
var storageAttrRE = regexp.MustCompile(`^(\^[A-Za-z0-9=&_.%-]{1,200})?$`)

// ValidExtID says whether an extension id is safe to use in a file name.
func ValidExtID(id string) bool { return extIDRE.MatchString(id) && id != "." && id != ".." }

// validateExtEntry checks the extensions.json add-on object that a manifest carries: it must be
// about the extension it is filed under, live in the profile location, and point (if it names a
// path at all) below the profile directory token.
func validateExtEntry(id string, entry map[string]json.RawMessage) error {
	if entry == nil {
		return nil
	}
	str := func(k string) (string, bool, error) {
		raw, ok := entry[k]
		if !ok {
			return "", false, nil
		}
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return "", true, fmt.Errorf("manifest: extension %q: %s is not a string", id, k)
		}
		return v, true, nil
	}
	if v, ok, err := str("id"); err != nil {
		return err
	} else if ok && v != id {
		return fmt.Errorf("manifest: extension entry id %q does not match %q", v, id)
	}
	if v, ok, err := str("location"); err != nil {
		return err
	} else if ok && v != "app-profile" {
		return fmt.Errorf("manifest: extension %q has location %q", id, v)
	}
	if v, ok, err := str("path"); err != nil {
		return err
	} else if ok {
		rest, found := strings.CutPrefix(v, ProfileToken+"/")
		if !found {
			return fmt.Errorf("manifest: extension %q path is outside the profile", id)
		}
		if _, err := fsutil.SafeRel(rest); err != nil {
			return fmt.Errorf("manifest: extension %q path: %w", id, err)
		}
	}
	return nil
}

// SplitStorageKey splits an ExtRecord.Storage key into the origin attribute suffix and the path.
func SplitStorageKey(k string) (attrs, rel string, err error) {
	attrs, rel, ok := strings.Cut(k, "|")
	if !ok || !storageAttrRE.MatchString(attrs) {
		return "", "", fmt.Errorf("bad extension storage key %q", k)
	}
	if _, err := fsutil.SafeRel(rel); err != nil {
		return "", "", err
	}
	return attrs, rel, nil
}

// Marshal is deterministic (Go sorts map keys), so equal content gives equal bytes.
func (m *Manifest) Marshal() ([]byte, error) { return json.Marshal(m) }

// NewerFormatError: the manifest was written by a later foxsync in a format this one does not know. It is not damaged:
// this computer must update, and must never replace it (DESIGN section 61). Every new format must raise v.
type NewerFormatError struct{ V int }

func (e *NewerFormatError) Error() string {
	return fmt.Sprintf("this version of foxsync is too old to read this profile's data (format %d); update foxsync on this computer", e.V)
}

// Parse validates a decrypted manifest received from the server/blob store.
func ParseManifest(b []byte) (*Manifest, error) {
	var ver struct { // read first: the rest of a newer format may not decode at all
		V int `json:"v"`
	}
	if err := json.Unmarshal(b, &ver); err == nil && ver.V > ManifestVersionChromeAll {
		return nil, &NewerFormatError{V: ver.V}
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if m.V < MinManifestVersion || m.V > ManifestVersionChromeAll {
		return nil, fmt.Errorf("manifest: unsupported version %d", m.V)
	}
	if (m.Fam != "" && m.Fam != FamChromium) || (m.V >= ManifestVersionChrome) != (m.Fam == FamChromium) {
		return nil, errors.New("manifest: unknown browser family")
	}
	if m.Gen < 0 || m.CreatedAt < 0 {
		return nil, errors.New("manifest: bad generation")
	}
	if m.Files == nil {
		m.Files = map[string]FileEntry{}
	}
	for k, v := range m.Prefs {
		nv, err := prefs.Normalise(v)
		if err != nil {
			return nil, fmt.Errorf("manifest pref %q: %w", k, err)
		}
		m.Prefs[k] = nv
	}
	var total int64
	for p, f := range m.Files {
		if _, err := fsutil.SafeRelPortable(p); err != nil { // Windows-only names are skipped at apply (Materialise)
			return nil, fmt.Errorf("manifest: %w", err)
		}
		if f.Size < 0 || f.Size > 1<<40 {
			return nil, errors.New("manifest: bad size")
		}
		total += f.Size
		for _, c := range f.Chunks {
			if len(c) != 64 {
				return nil, errors.New("manifest: bad chunk id")
			}
		}
	}
	if err := m.Look.Validate(); err != nil {
		return nil, err
	}
	if m.Bookmarks != nil {
		validate := m.Bookmarks.Validate
		if m.Fam == FamChromium {
			validate = m.Bookmarks.ValidateChromium
		}
		if err := validate(); err != nil {
			return nil, fmt.Errorf("manifest: %w", err)
		}
	}
	chunksOK := func(f FileEntry) error {
		if f.Size < 0 || f.Size > 1<<40 {
			return errors.New("manifest: bad size")
		}
		for _, c := range f.Chunks {
			if len(c) != 64 {
				return errors.New("manifest: bad chunk id")
			}
		}
		return nil
	}
	for id, r := range m.Extensions {
		if !ValidExtID(id) || r == nil {
			return nil, fmt.Errorf("manifest: bad extension id %q", id)
		}
		if err := validateExtEntry(id, r.Entry); err != nil {
			return nil, err
		}
		if r.XPI != nil {
			if err := chunksOK(*r.XPI); err != nil {
				return nil, err
			}
		}
		for k, f := range r.Storage {
			if _, _, err := SplitStorageKey(k); err != nil {
				return nil, fmt.Errorf("manifest: %w", err)
			}
			if err := chunksOK(f); err != nil {
				return nil, err
			}
		}
	}
	// a decided entry that sits in the open list (an early test build wrote them there) is moved to its own list
	open := m.Conflicts[:0:0]
	for _, c := range m.Conflicts {
		if c.Decided() {
			m.Decided = append(m.Decided, c)
		} else {
			open = append(open, c)
		}
	}
	if len(open) != len(m.Conflicts) {
		m.Conflicts = open
	}
	for _, l := range [][]ConflictEntry{m.Conflicts, m.Decided} {
		for _, c := range l {
			if c.Kept != "local" && c.Kept != "remote" {
				return nil, errors.New("manifest: bad conflict entry")
			}
		}
	}
	m.splitFrozen()
	return &m, nil
}

// FileEntries lists every file entry of the manifest: plain files, extension XPIs and storage.
func (m *Manifest) FileEntries() []FileEntry {
	var out []FileEntry
	for _, f := range m.Files {
		out = append(out, f)
	}
	for _, r := range m.Extensions {
		if r.XPI != nil {
			out = append(out, *r.XPI)
		}
		for _, f := range r.Storage {
			out = append(out, f)
		}
	}
	return out
}

// OtherFile returns the FileEntry a file-kind conflict entry keeps its losing side in.
func (c ConflictEntry) OtherFile() (FileEntry, bool) {
	switch c.Kind {
	case "file", "history", "extension-file":
		var f FileEntry
		if json.Unmarshal(c.Other, &f) == nil && len(f.Chunks) > 0 {
			return f, true
		}
	}
	return FileEntry{}, false
}

// OtherFiles lists every file content an entry keeps for a swap: the losing file and the losing storage unit.
func (c ConflictEntry) OtherFiles() []FileEntry {
	var out []FileEntry
	if f, ok := c.OtherFile(); ok {
		out = append(out, f)
	}
	for _, f := range c.Unit {
		out = append(out, f)
	}
	return out
}

// Blobs lists every content blob id the manifest references, including the chunks kept alive by
// open file conflict entries (not the manifest blob itself, not decided entries).
func (m *Manifest) Blobs() []string {
	seen := map[string]bool{}
	var out []string
	add := func(f FileEntry) {
		for _, c := range f.Chunks {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	for _, f := range m.FileEntries() {
		add(f)
	}
	// Only the open entries keep their loser's content alive. A decided entry needs the loser's identity (to recognise it
	// again), not its content, so it never pins chunks: decisions do not expire and would otherwise keep every loser forever,
	// and a chunk the server has dropped meanwhile would make every later commit of the layer fail.
	for _, c := range m.Conflicts {
		for _, f := range c.OtherFiles() {
			add(f)
		}
	}
	return out
}

// Size is the total plaintext size of the layer's files.
func (m *Manifest) Size() int64 {
	var n int64
	for _, f := range m.FileEntries() {
		n += f.Size
	}
	return n
}

// Stamp sets the version 2 identity of a manifest that is about to be committed: the synced profile and layer it belongs to,
// the snapshot it is committed on ("" for the first) and its generation, which is above every generation in parentGens and
// above floor (the highest generation this device has seen for the layer), so it also grows after a restore of an old
// snapshot.
func (m *Manifest) Stamp(profileID, layer, parent string, parentGens []int64, floor, now int64) {
	g := floor
	for _, p := range parentGens {
		g = max(g, p)
	}
	m.V, m.ProfileID, m.Layer, m.Parent, m.Gen, m.CreatedAt = VersionFor(m.Fam), profileID, layer, parent, g+1, now
}

// CheckIdentity verifies, for a manifest read from the server, that it belongs to the profile and layer the caller asked
// for. A version 2 manifest must name them exactly; a version 1 manifest names only its layer.
func (m *Manifest) CheckIdentity(profileID, layer string) error {
	if m.Layer != "" && m.Layer != layer {
		return fmt.Errorf("manifest: it belongs to layer %q, not %q (the server offered the wrong snapshot)", m.Layer, layer)
	}
	if m.V < 2 {
		return nil
	}
	if m.ProfileID != profileID {
		return errors.New("manifest: it belongs to a different synced profile (the server offered the wrong snapshot)")
	}
	if m.Layer != layer || m.Gen < 1 {
		return errors.New("manifest: its identity is incomplete")
	}
	return nil
}

// Canonical re-marshals a manifest without its Conflicts audit trail, bookmark tombstones and version 2 identity: two
// manifests with equal canonical bytes hold the same content.
func Canonical(raw []byte) []byte {
	m, err := ParseManifest(raw)
	if err != nil {
		return raw
	}
	m.V, m.ProfileID, m.Parent, m.Gen, m.CreatedAt = VersionFor(m.Fam), "", "", 0, 0
	m.Conflicts, m.Decided = nil, nil
	for name := range m.Prefs {
		if policy.SeedPref(name) {
			delete(m.Prefs, name)
		}
	}
	m.ChangedAt = nil
	if m.Bookmarks != nil && m.Bookmarks.Tombstones != nil {
		t := *m.Bookmarks
		t.Tombstones = nil
		m.Bookmarks = &t
	}
	b, err := m.Marshal()
	if err != nil {
		return raw
	}
	return b
}

// Stabilise copies mtimes and modes from base for files whose content did not change, so that
// touching a file without changing it (or holding it with this computer's permissions) does not produce a new snapshot.
func (m *Manifest) Stabilise(base *Manifest) {
	if base == nil {
		return
	}
	m.stabiliseExt(base)
	if m.Look != nil && m.Look.Same(base.Look) {
		m.Look.From = base.Look.From // unchanged: keep where it came from
	}
	for p, f := range m.Files {
		if b, ok := base.Files[p]; ok && SameContent(f, b) {
			f.MTime, f.Mode = b.MTime, b.Mode
			m.Files[p] = f
		}
	}
}

// SameContent says whether two entries hold the same bytes. The permissions are left out on purpose: a restore writes
// 0600 or 0644 whatever the entry says (ClampFileMode), the umask differs per computer (0664) and Windows reports 0666
// for everything, so a differing mode only says which computer wrote the file, never that somebody changed it.
func SameContent(a, b FileEntry) bool {
	return a.Size == b.Size && slices.Equal(a.Chunks, b.Chunks)
}

func sameEntry(a, b FileEntry) bool { return SameContent(a, b) }

// StabiliseExt does the same for extension XPIs and storage files.
func (m *Manifest) stabiliseExt(base *Manifest) {
	for id, r := range m.Extensions {
		br := base.Extensions[id]
		if br == nil {
			continue
		}
		if r.XPI != nil && br.XPI != nil && SameContent(*r.XPI, *br.XPI) {
			r.XPI.MTime, r.XPI.Mode = br.XPI.MTime, br.XPI.Mode
		}
		for k, f := range r.Storage {
			bf, ok := br.Storage[k]
			if ok && IsOriginMetaKey(k) {
				r.Storage[k] = bf // written once, then never a change: every computer keeps its own (section 63)
				continue
			}
			// localStorage's usage number is Firefox's own arithmetic over data.sqlite: with the same data, no change
			if data, is := strings.CutSuffix(k, "/usage"); ok && is && strings.HasSuffix(data, "|ls") {
				d, dok := r.Storage[data+"/data.sqlite"]
				bd, bdok := br.Storage[data+"/data.sqlite"]
				if dok && bdok && SameContent(d, bd) {
					r.Storage[k] = bf
					continue
				}
			}
			if ok && SameContent(f, bf) {
				f.MTime, f.Mode = bf.MTime, bf.Mode
				r.Storage[k] = f
			}
		}
	}
}
