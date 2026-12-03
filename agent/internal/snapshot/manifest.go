// Package snapshot turns a local profile directory into per-layer manifests plus the content
// chunks they reference (and the reverse, in Materialise).
//
// Layout of a layer manifest (DESIGN section 3), JSON then age(zstd()) as a blob:
//
//	{"v":1,"layer":"common","prefs":{...},"bookmarks":{...},"files":{"path":{mode,mtime,size,chunks}}}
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
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/prefs"
)

const ManifestVersion = 1

type FileEntry struct {
	Mode   uint32   `json:"mode"`
	MTime  int64    `json:"mtime"` // unix seconds
	Size   int64    `json:"size"`
	Chunks []string `json:"chunks"`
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
	Kind  string          `json:"kind"` // pref | bookmark | extension | keyed-json | file | history
	Key   string          `json:"key"`
	Kept  string          `json:"kept"` // local | remote
	Other json.RawMessage `json:"other"`
	At    int64           `json:"at"` // unix seconds of the merge
}

type Manifest struct {
	V          int                   `json:"v"`
	Layer      string                `json:"layer"`
	Prefs      map[string]any        `json:"prefs,omitempty"`
	Bookmarks  *places.Tree          `json:"bookmarks,omitempty"`
	Extensions map[string]*ExtRecord `json:"extensions,omitempty"`
	ExtSchema  int                   `json:"ext_schema,omitempty"` // extensions.json schemaVersion
	Files      map[string]FileEntry  `json:"files"`
	Conflicts  []ConflictEntry       `json:"conflicts,omitempty"`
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

// Parse validates a decrypted manifest received from the server/blob store.
func ParseManifest(b []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if m.V != ManifestVersion {
		return nil, fmt.Errorf("manifest: unsupported version %d", m.V)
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
		if _, err := fsutil.SafeRel(p); err != nil {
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
	if m.Bookmarks != nil {
		if err := m.Bookmarks.Validate(); err != nil {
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
	for _, c := range m.Conflicts {
		if c.Kept != "local" && c.Kept != "remote" {
			return nil, errors.New("manifest: bad conflict entry")
		}
	}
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

// Blobs lists every content blob id the manifest references, including the chunks kept alive by
// file conflict entries (not the manifest blob itself).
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
	for _, c := range m.Conflicts {
		if f, ok := c.OtherFile(); ok {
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

// Canonical re-marshals a manifest without its Conflicts audit trail and bookmark tombstones: two manifests with equal
// canonical bytes hold the same content.
func Canonical(raw []byte) []byte {
	m, err := ParseManifest(raw)
	if err != nil {
		return raw
	}
	m.Conflicts = nil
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

// Stabilise copies mtimes from base for files whose content and mode did not change, so that
// touching a file without changing it does not produce a new snapshot.
func (m *Manifest) Stabilise(base *Manifest) {
	if base == nil {
		return
	}
	m.stabiliseExt(base)
	for p, f := range m.Files {
		b, ok := base.Files[p]
		if !ok || b.Mode != f.Mode || b.Size != f.Size || len(b.Chunks) != len(f.Chunks) {
			continue
		}
		same := true
		for i := range f.Chunks {
			if f.Chunks[i] != b.Chunks[i] {
				same = false
				break
			}
		}
		if same {
			f.MTime = b.MTime
			m.Files[p] = f
		}
	}
}

func sameEntry(a, b FileEntry) bool {
	if a.Mode != b.Mode || a.Size != b.Size || len(a.Chunks) != len(b.Chunks) {
		return false
	}
	for i := range a.Chunks {
		if a.Chunks[i] != b.Chunks[i] {
			return false
		}
	}
	return true
}

// StabiliseExt does the same for extension XPIs and storage files.
func (m *Manifest) stabiliseExt(base *Manifest) {
	for id, r := range m.Extensions {
		br := base.Extensions[id]
		if br == nil {
			continue
		}
		if r.XPI != nil && br.XPI != nil && sameEntry(*r.XPI, *br.XPI) {
			r.XPI.MTime = br.XPI.MTime
		}
		for k, f := range r.Storage {
			if bf, ok := br.Storage[k]; ok && sameEntry(f, bf) {
				f.MTime = bf.MTime
				r.Storage[k] = f
			}
		}
	}
}
