// Package snapshot turns a local profile directory into per-layer manifests plus the content
// chunks they reference (and the reverse, in Materialise).
//
// Layout of a layer manifest (DESIGN section 3), JSON then age(zstd()) as a blob:
//
//	{"v":1,"layer":"common","prefs":{...},"bookmarks":{...},"files":{"path":{mode,mtime,size,chunks}}}
//
// Seams for later phases: Extensions (phase 3: per-extension records with UUID remapping and
// cross-browser compatibility) is carried as opaque JSON; the merge engine will operate on
// Manifest values.
package snapshot

import (
	"encoding/json"
	"errors"
	"fmt"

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

type Manifest struct {
	V          int                  `json:"v"`
	Layer      string               `json:"layer"`
	Prefs      map[string]any       `json:"prefs,omitempty"`
	Bookmarks  *places.Tree         `json:"bookmarks,omitempty"`
	Extensions json.RawMessage      `json:"extensions,omitempty"` // TODO(phase 3): per-extension records + UUID remap
	Files      map[string]FileEntry `json:"files"`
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
	return &m, nil
}

// Blobs lists every blob id the manifest references (chunks only).
func (m *Manifest) Blobs() []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range m.Files {
		for _, c := range f.Chunks {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out
}

// Size is the total plaintext size of the layer's files.
func (m *Manifest) Size() int64 {
	var n int64
	for _, f := range m.Files {
		n += f.Size
	}
	return n
}

// Stabilise copies mtimes from base for files whose content and mode did not change, so that
// touching a file without changing it does not produce a new snapshot.
func (m *Manifest) Stabilise(base *Manifest) {
	if base == nil {
		return
	}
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
