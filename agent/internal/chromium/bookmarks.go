package chromium

import (
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"
	"unicode/utf16"

	"foxsync/internal/places"
)

// The Bookmarks file of a Chromium profile is read into the same normalised tree the Firefox side uses (places.Tree),
// so the bookmark merge of DESIGN section 50 applies unchanged. The three permanent folders of Chromium map to the
// Places roots: bookmark_bar = toolbar, other = unfiled, synced (mobile) = mobile; the root itself is "root________".
// Node guids are Chromium's own (UUIDs), times are converted between Chromium's microseconds since 1601 and Unix
// microseconds.

const webkitEpochUS = 11644473600000000 // microseconds between 1601-01-01 and 1970-01-01

// Fallback guids, ids and names of the permanent folders, as Chromium 156 writes them.
var permanent = []struct {
	Key, Guid, ID, Name, Root string
}{
	{"bookmark_bar", "0bc5d13f-2cba-5d74-951f-3f233fe6c908", "1", "Bookmarks bar", "toolbar_____"},
	{"other", "82b081ec-3dd3-529c-8475-ab6c344590dd", "2", "Other bookmarks", "unfiled_____"},
	{"synced", "4cf2e351-0e85-532b-bb37-df045d8f8d0f", "3", "Mobile bookmarks", "mobile______"},
}

type bmNode struct {
	Children     []bmNode          `json:"children,omitempty"`
	DateAdded    string            `json:"date_added,omitempty"`
	DateLastUsed string            `json:"date_last_used,omitempty"`
	DateModified string            `json:"date_modified,omitempty"`
	GUID         string            `json:"guid,omitempty"`
	ID           string            `json:"id,omitempty"`
	MetaInfo     map[string]string `json:"meta_info,omitempty"`
	Name         string            `json:"name"`
	Type         string            `json:"type"`
	URL          string            `json:"url,omitempty"`
}

// MarshalJSON writes folders with a children list (even an empty one, as the browser does) and bookmarks without.
func (n bmNode) MarshalJSON() ([]byte, error) {
	m := map[string]any{"name": n.Name, "type": n.Type}
	set := func(k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	set("date_added", n.DateAdded)
	set("date_last_used", n.DateLastUsed)
	set("date_modified", n.DateModified)
	set("guid", n.GUID)
	set("id", n.ID)
	set("url", n.URL)
	if len(n.MetaInfo) > 0 {
		m["meta_info"] = n.MetaInfo
	}
	if n.Type == "folder" {
		kids := n.Children
		if kids == nil {
			kids = []bmNode{}
		}
		m["children"] = kids
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// bmFile keeps every root as it stands: only the three permanent folders (and Opera's userRoot) are read as folders,
// the rest (Opera's speed dials, unsorted bookmarks, pinboards, whatever another browser adds) is written back as found.
type bmFile struct {
	Checksum     string                     `json:"checksum,omitempty"`
	Roots        map[string]json.RawMessage `json:"roots"`
	SyncMetadata string                     `json:"sync_metadata,omitempty"`
	Version      int                        `json:"version"`
}

// Opera keeps what it shows as "Other bookmarks" in custom_root.userRoot, beside folders of its own; its "other" is
// "Imported bookmarks". foxsync syncs userRoot as the other browsers' "other", with the imported ones after it.
const (
	customRoot    = "custom_root"
	operaUserRoot = "userRoot"
)

func (f *bmFile) node(key string) (bmNode, bool) {
	var n bmNode
	raw, ok := f.Roots[key]
	if !ok || json.Unmarshal(raw, &n) != nil {
		return bmNode{}, false
	}
	return n, true
}

// custom returns Opera's extra folders (nil for every other browser).
func (f *bmFile) custom() map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(f.Roots[customRoot], &m) != nil {
		return nil
	}
	return m
}

func toUnixUS(wk string) int64 {
	n, err := strconv.ParseInt(wk, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n - webkitEpochUS
}

func toWebkit(us int64) string {
	if us <= 0 {
		return "0"
	}
	return strconv.FormatInt(us+webkitEpochUS, 10)
}

// derivedGUID makes a stable UUID-shaped id for a node a (very old) file does not give one.
func derivedGUID(parent string, index int, n bmNode) string {
	h := sha1.Sum([]byte(fmt.Sprintf("%s\x00%d\x00%s\x00%s\x00%s", parent, index, n.Type, n.Name, n.URL)))
	h[6] = h[6]&0x0f | 0x50
	h[8] = h[8]&0x3f | 0x80
	x := hex.EncodeToString(h[:16])
	return x[0:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:32]
}

// DecodeBookmarks reads a Bookmarks file into the normalised tree. A bookmark's change time is its creation time
// (Chromium records no edit time for them; it changes when the user touches them, which must not look like an edit).
func DecodeBookmarks(b []byte) (*places.Tree, error) {
	var f bmFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("Bookmarks: %w", err)
	}
	t := &places.Tree{Nodes: map[string]places.Node{"root________": {Type: places.TypeFolder}}}
	used := map[string]bool{}
	var walk func(parent string, kids []bmNode)
	walk = func(parent string, kids []bmNode) {
		idx := 0
		for _, c := range kids {
			var typ int
			switch {
			case c.Type == "url" && c.URL != "":
				typ = places.TypeBookmark
			case c.Type == "folder":
				typ = places.TypeFolder
			default:
				continue
			}
			g := c.GUID
			if !places.ValidUUIDGuid(g) || used[g] || places.RootGUIDs[g] { // a guid that is no UUID (an old or hand-made file) is replaced: the tree is validated before it is uploaded
				g = derivedGUID(parent, idx, c)
				for used[g] {
					g = derivedGUID(g, idx, c)
				}
			}
			used[g] = true
			n := places.Node{Parent: parent, Type: typ, Index: idx, Title: c.Name, URL: c.URL, Added: toUnixUS(c.DateAdded)}
			n.Modified = n.Added
			if typ == places.TypeFolder {
				if m := toUnixUS(c.DateModified); m > n.Added {
					n.Modified = m
				}
			}
			t.Nodes[g] = n
			idx++
			if typ == places.TypeFolder {
				walk(g, c.Children)
			}
		}
	}
	for i, p := range permanent {
		r, ok := f.node(p.Key)
		if p.Key == "other" {
			var user bmNode
			if json.Unmarshal(f.custom()[operaUserRoot], &user) == nil && user.Type == "folder" {
				user.Children = append(user.Children, r.Children...)
				r, ok = user, true
			}
		}
		if !ok {
			continue
		}
		t.Nodes[p.Root] = places.Node{Parent: "root________", Type: places.TypeFolder, Index: i}
		walk(p.Root, r.Children)
	}
	return t, nil
}

func timeNowUS() int64 { return time.Now().UnixMicro() }

func utf16le(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(out[2*i:], c)
	}
	return out
}

// checksum is the value Chromium keeps in the Bookmarks file: MD5 over every node in file order (the three permanent
// folders first, then depth first) of its id, its name (UTF-16, little endian), its type and, for a bookmark, its address.
// Opera adds its own folders after them, by name (checked against a file Opera 142 wrote).
func checksum(f *bmFile) string {
	h := md5.New()
	var walk func(n bmNode)
	walk = func(n bmNode) {
		h.Write([]byte(n.ID))
		h.Write(utf16le(n.Name))
		h.Write([]byte(n.Type))
		if n.Type == "url" {
			h.Write([]byte(n.URL))
			return
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	for _, p := range permanent {
		n, _ := f.node(p.Key)
		walk(n)
	}
	custom := f.custom()
	keys := make([]string, 0, len(custom))
	for k := range custom {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		var n bmNode
		if json.Unmarshal(custom[k], &n) == nil {
			walk(n)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Checksum computes the checksum of a Bookmarks file's roots (for tests and diagnostics); "" when the file cannot be read.
func Checksum(b []byte) string {
	var f bmFile
	if json.Unmarshal(b, &f) != nil {
		return ""
	}
	return checksum(&f)
}

// StoredChecksum is the checksum a Bookmarks file claims.
func StoredChecksum(b []byte) string {
	var f bmFile
	if json.Unmarshal(b, &f) != nil {
		return ""
	}
	return f.Checksum
}

// EncodeBookmarks writes the tree as a Bookmarks file with a fresh checksum. local is the profile's present Bookmarks
// file (nil when there is none): its permanent folders, the ids and extra data (meta_info, last used) of the nodes the
// tree keeps, and its sync metadata are carried over, so the browser sees an edit of the file it knows.
func EncodeBookmarks(t *places.Tree, local []byte) ([]byte, error) {
	if t == nil {
		return nil, errors.New("no bookmarks")
	}
	var lf bmFile
	if len(local) > 0 {
		_ = json.Unmarshal(local, &lf)
	}
	type extra struct {
		id, lastUsed string
		meta         map[string]string
	}
	known := map[string]extra{}
	maxID := int64(len(permanent))
	var collect func(n bmNode)
	collect = func(n bmNode) {
		if n.GUID != "" {
			known[n.GUID] = extra{n.ID, n.DateLastUsed, n.MetaInfo}
		}
		if v, err := strconv.ParseInt(n.ID, 10, 64); err == nil && v > maxID {
			maxID = v
		}
		for _, c := range n.Children {
			collect(c)
		}
	}
	for k := range lf.Roots {
		if n, ok := lf.node(k); ok {
			collect(n)
		}
	}
	custom := lf.custom()
	for _, raw := range custom {
		var n bmNode
		if json.Unmarshal(raw, &n) == nil {
			collect(n)
		}
	}
	usedID := map[string]bool{}
	now := toWebkit(timeNowUS())
	var build func(guid string) bmNode
	build = func(guid string) bmNode {
		n := t.Nodes[guid]
		out := bmNode{GUID: guid, Name: n.Title, DateAdded: toWebkit(n.Added), DateLastUsed: "0"}
		if out.DateAdded == "0" {
			out.DateAdded = now
		}
		if x, ok := known[guid]; ok {
			out.DateLastUsed, out.MetaInfo = x.lastUsed, x.meta
			if out.DateLastUsed == "" {
				out.DateLastUsed = "0"
			}
			if x.id != "" && !usedID[x.id] {
				out.ID = x.id
			}
		}
		if out.ID == "" {
			for {
				maxID++
				if id := strconv.FormatInt(maxID, 10); !usedID[id] {
					out.ID = id
					break
				}
			}
		}
		usedID[out.ID] = true
		if n.Type == places.TypeFolder {
			out.Type = "folder"
			out.DateModified = toWebkit(n.Modified)
			if out.DateModified == "0" {
				out.DateModified = out.DateAdded
			}
			out.Children = []bmNode{}
			for _, c := range t.Children(guid) {
				if cn := t.Nodes[c]; cn.Type == places.TypeBookmark || cn.Type == places.TypeFolder {
					out.Children = append(out.Children, build(c))
				}
			}
		} else {
			out.Type = "url"
			out.URL = n.URL
		}
		return out
	}
	roots := map[string]bmNode{}
	for _, p := range permanent {
		usedID[p.ID] = true
	}
	for _, p := range permanent {
		lr, had := lf.node(p.Key)
		r := bmNode{GUID: p.Guid, ID: p.ID, Name: p.Name, Type: "folder", DateAdded: now, DateLastUsed: "0", DateModified: "0", Children: []bmNode{}}
		if had {
			if lr.GUID != "" {
				r.GUID = lr.GUID
			}
			if lr.ID != "" {
				r.ID = lr.ID
			}
			if lr.Name != "" {
				r.Name = lr.Name
			}
			if lr.DateAdded != "" {
				r.DateAdded = lr.DateAdded
			}
		}
		if _, ok := t.Nodes[p.Root]; ok {
			for _, c := range t.Children(p.Root) {
				if cn := t.Nodes[c]; cn.Type == places.TypeBookmark || cn.Type == places.TypeFolder {
					r.Children = append(r.Children, build(c))
				}
			}
		}
		if had && lr.DateModified != "" {
			r.DateModified = lr.DateModified
		}
		roots[p.Key] = r
	}
	// a tree that has bookmarks in the (Firefox only) menu folder: they go to the bookmarks bar's end
	if _, ok := t.Nodes["menu________"]; ok {
		r := roots["bookmark_bar"]
		for _, c := range t.Children("menu________") {
			r.Children = append(r.Children, build(c))
		}
		roots["bookmark_bar"] = r
	}
	// Opera: the synced "other" folder is its userRoot; what was imported stays in "other"
	var user bmNode
	opera := json.Unmarshal(custom[operaUserRoot], &user) == nil && user.Type == "folder"
	if opera {
		imported := map[string]bool{}
		if old, ok := lf.node("other"); ok {
			for _, c := range old.Children {
				imported[c.GUID] = true
			}
		}
		other := roots["other"]
		user.Children, other.Children = []bmNode{}, []bmNode{}
		for _, c := range roots["other"].Children {
			if imported[c.GUID] {
				other.Children = append(other.Children, c)
			} else {
				user.Children = append(user.Children, c)
			}
		}
		roots["other"] = other
	}
	out := bmFile{Roots: map[string]json.RawMessage{}, SyncMetadata: lf.SyncMetadata, Version: 1}
	for k, raw := range lf.Roots {
		out.Roots[k] = raw
	}
	enc1 := func(v any) (json.RawMessage, error) {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		err := e.Encode(v)
		return bytes.TrimSpace(b.Bytes()), err
	}
	for k, n := range roots {
		raw, err := enc1(n)
		if err != nil {
			return nil, err
		}
		out.Roots[k] = raw
	}
	if opera {
		raw, err := enc1(user)
		if err != nil {
			return nil, err
		}
		custom[operaUserRoot] = raw
		if out.Roots[customRoot], err = enc1(custom); err != nil {
			return nil, err
		}
	}
	out.Checksum = checksum(&out)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "   ")
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// BookmarkGUIDs lists the node guids of a decoded tree sorted (tests).
func BookmarkGUIDs(t *places.Tree) []string {
	var g []string
	for k := range t.Nodes {
		g = append(g, k)
	}
	sort.Strings(g)
	return g
}
