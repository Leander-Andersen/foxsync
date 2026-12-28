// Package merge is the 3-way merge engine (DESIGN section 4): it merges the manifests of one
// layer, (base, local, remote) -> merged, without touching the network or the profile.
//
// Rules: prefs per key; bookmarks per guid with tombstones; extensions per id (and per field of
// the extensions.json entry, per storage file); keyed JSON per entry (containers.json by
// userContextId, handlers.json by mime type / scheme); other files opaque (one side changed ->
// take it; both -> later mtime wins). places.sqlite additionally gets a union of the losing
// side's history rows. Whenever both sides changed the same thing differently, the loser is
// recorded in the merged manifest's Conflicts, so nothing is silently lost.
//
// Ties without a clock (prefs have no timestamp) go to the local side: the device that pushes
// last is the later one in server time. A deletion never beats a modification.
package merge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
)

// Store gives the merge access to blob content and lets it content-address new blobs.
type Store interface {
	Get(id string) ([]byte, error) // verified plaintext of a chunk
	ID(pt []byte) string           // blob id of a plaintext chunk
}

type Options struct {
	Store Store
	Now   int64 // unix seconds, stamped on conflict entries and tombstones
	// MaxChunk is the largest plaintext chunk (crypt.ChunkSize).
	MaxChunk int
	// TmpDir is where scratch files with decrypted content go (a private directory under the data
	// dir). Empty: the system temp directory (tests only).
	TmpDir string
	// Rules: rule kind -> "auto" | "ask" (RuleKinds; absent = the kind's default). A kind set to "ask" is merged the
	// same way (the profile keeps working) but its conflict entries need the owner instead of being auto-resolved.
	Rules map[string]string
	// PlainContainers merges containers.json by number, as versions before container ids did (tests of them).
	PlainContainers bool
	// When the local and the remote changes were made, if the manifests do not say (Manifest.ChangedAt): LocalAts per
	// rule kind, else LocalAt, else Now; RemoteAt (the commit time of the remote head) for the remote side. "Newest
	// wins" compares them; at an equal second the larger value wins, so every computer picks the same one.
	LocalAt  int64
	LocalAts map[string]int64
	RemoteAt int64
	// RemoteServerAt: when the server created the remote head (unix seconds, 0 = unknown). No remote change time, and no
	// bookmark or file time of the remote side, counts as later than this; no local time counts as later than Now.
	RemoteServerAt int64
	// ServerNow: the server's clock now (unix seconds, from the Date header of its last answer; 0 = unknown). A local
	// time is never later than that either, so a local clock running ahead cannot win.
	ServerNow int64
}

// clampL: a local time is never later than now (a clock that runs ahead must not win everything).
func (m *merger) clampL(t int64) int64 {
	lim := m.o.Now
	if s := m.o.ServerNow; s > 0 && (lim == 0 || s < lim) {
		lim = s
	}
	if lim > 0 && t > lim {
		return lim
	}
	return t
}

// clampR: a remote time is never later than the moment the server created the remote head (or, without that, the
// time the remote computer stamped on it).
func (m *merger) clampR(t int64) int64 {
	lim := m.o.RemoteServerAt
	if lim == 0 {
		lim = m.o.RemoteAt
	}
	if lim == 0 {
		lim = m.rCreated
	}
	if lim > 0 && t > lim {
		return lim
	}
	return t
}

// localAt: when the local side changed a value of a rule kind: its own time (kind:key, then kind), else the
// options, else the time the local manifest was stamped, else now.
func (m *merger) localAt(kind, key string) int64 {
	t := m.lAts[kind+":"+key]
	if t <= 0 {
		t = m.lAts[kind]
	}
	if t <= 0 {
		t = m.o.LocalAts[kind]
	}
	if t <= 0 {
		t = m.o.LocalAt
	}
	if t <= 0 && m.noBase {
		return 0 // never synced: what the server already has comes first, this computer's different values are listed
	}
	if t <= 0 {
		t = m.lCreated
	}
	if t <= 0 {
		t = m.o.Now
	}
	return m.clampL(t)
}

// remoteAt: the same for the remote side (fallback: when the remote manifest was stamped).
func (m *merger) remoteAt(kind, key string) int64 {
	t := m.rAts[kind+":"+key]
	if t <= 0 {
		t = m.rAts[kind]
	}
	if t <= 0 {
		t = m.o.RemoteAt
	}
	if t <= 0 {
		t = m.rCreated
	}
	return m.clampR(t)
}

// lostBefore: the remote head already lists this very local value as the loser of a decision (a computer whose
// browser stayed open keeps re-merging its old change against the same head: that change has lost already, it must
// neither win later because a file got rewritten nor be recorded again).
//
// Only while the local value is not newer than the listed loss: a value chosen again on purpose (edited back to it
// later) is a new change and may win.
func (m *merger) lostBefore(kind, key string, lv any, lAt int64) bool {
	for _, c := range m.listed() {
		if c.Kind == kind && c.Key == key && len(c.Other) > 0 && sameLoser(c, lv) {
			// chosen again on purpose: dated after the loss, and after the decision that closed it
			if c.OtherAt > 0 && lAt > c.OtherAt && (c.Resolved == 0 || lAt > c.Resolved) {
				continue
			}
			return true
		}
	}
	return false
}

// listed: every entry of the remote head that remembers a loser: the open ones and the owner's decisions.
func (m *merger) listed() []snapshot.ConflictEntry {
	if len(m.rDec) == 0 {
		return m.rConf
	}
	return append(append([]snapshot.ConflictEntry(nil), m.rConf...), m.rDec...)
}

// sameLoser says whether v is the value the entry lists as its loser. An entry that records only some parts of a
// value (Parts: a bookmark's title, a look's icon) is compared on those parts only: what it stored as the loser can
// carry the other side's untouched parts too (after "Use other side" it is the merged value), which never equals a
// stale computer's whole value.
func sameLoser(c snapshot.ConflictEntry, v any) bool {
	if c.Kind == "bookmark" && len(c.Parts) == 0 && bmIdentityOK(c.Other) {
		// a bookmark without parts (delete versus change) is the same one when its identity is: its position and dates move
		// whenever a sibling is added or the browser touches it
		b, _ := json.Marshal(v)
		if eq, ok := samePartsOf(c.Kind, bmIdentity, c.Other, b); ok {
			return eq
		}
	}
	if len(c.Parts) > 0 {
		b, _ := json.Marshal(v)
		if eq, ok := samePartsOf(c.Kind, c.Parts, c.Other, b); ok {
			return eq
		}
	}
	return compact(c.Other) == canonVal(v)
}

// samePartsOf compares two encoded values on the named parts. ok is false when the kind has no parts or a value cannot
// be read (the caller then compares the whole value).
func samePartsOf(kind string, parts []string, a, b []byte) (eq, ok bool) {
	switch kind {
	case "bookmark":
		var x, y places.Node
		if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
			return false, false
		}
		for _, p := range parts {
			switch p {
			case "parent":
				eq = x.Parent == y.Parent
			case "title":
				eq = x.Title == y.Title
			case "url":
				eq = x.URL == y.URL
			case "type":
				eq = x.Type == y.Type
			default:
				return false, false
			}
			if !eq {
				return false, true
			}
		}
		return true, true
	case "look":
		var x, y snapshot.Look
		if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
			return false, false
		}
		for _, p := range parts {
			switch p {
			case "icon":
				eq = x.Avatar == y.Avatar && string(x.AvatarData) == string(y.AvatarData)
			case "theme":
				eq = x.ThemeID == y.ThemeID && x.ThemeFg == y.ThemeFg && x.ThemeBg == y.ThemeBg
			default:
				return false, false
			}
			if !eq {
				return false, true
			}
		}
		return true, true
	}
	return false, false
}

// localWinsAt decides who wins a value both sides changed: never a value that lost before, else the newest.
func (m *merger) localWinsAt(kind, key string, lAt, rAt int64, lv, rv any) bool {
	if m.lostBefore(kind, key, lv, lAt) {
		return false
	}
	return newest(lAt, rAt, lv, rv)
}

// laterF is laterFile with the file times clamped like every other change time.
func (m *merger) laterF(l, r snapshot.FileEntry) bool {
	l.MTime, r.MTime = m.clampL(l.MTime), m.clampR(r.MTime)
	return laterFile(l, r)
}

// keptTime is the date of a value in the merged manifest: the date of the side whose value was kept (when an older
// change wins because the newer one had lost before, the newer date must not travel with it); the later of the two
// when the merge made a new value or both agree.
func keptTime(k string, out, l, r *snapshot.Manifest) int64 {
	lt, rt := l.ChangedAt[k], r.ChangedAt[k]
	if lt == 0 || rt == 0 {
		return max(lt, rt)
	}
	same := func(a, b any) bool { return jsonEq(a, b) }
	var eqL, eqR bool
	switch {
	case strings.HasPrefix(k, "pref:"):
		n := strings.TrimPrefix(k, "pref:")
		eqL, eqR = same(out.Prefs[n], l.Prefs[n]), same(out.Prefs[n], r.Prefs[n])
	case strings.HasPrefix(k, "extension:"):
		n := strings.TrimPrefix(k, "extension:")
		eqL, eqR = same(out.Extensions[n], l.Extensions[n]), same(out.Extensions[n], r.Extensions[n])
	case k == "look":
		eqL, eqR = out.Look.Same(l.Look), out.Look.Same(r.Look)
	}
	switch {
	case eqL && !eqR:
		return lt
	case eqR && !eqL:
		return rt
	}
	return max(lt, rt)
}

type Result struct {
	Notes    []string // things the merge could not do fully, to be logged (a keyword that clashed)
	Manifest *snapshot.Manifest
	NewBlobs map[string][]byte // id -> plaintext, to be uploaded before the commit
	// Renumber: containers of the local side that got another number, local -> in Manifest (DESIGN section 68). The
	// computer's cookies and site data still are under the local number.
	Renumber map[int64]int64
	New      []snapshot.ConflictEntry
}

type merger struct {
	renumber           map[int64]int64
	skipFile           func(string) bool
	o                  Options
	newBlob            map[string][]byte
	out                []snapshot.ConflictEntry
	fam                string                   // browser family of the layer being merged (snapshot.FamChromium or "")
	rConf              []snapshot.ConflictEntry // the remote head's conflict list
	rDec               []snapshot.ConflictEntry // the remote head's decided entries
	lCreated, rCreated int64
	noBase             bool
	baseV              int   // manifest version of the base
	baseGen, baseAt    int64 // generation and time of the base
	notes              []string
	kAt                [2]int64 // file times of the keyed-JSON file being merged (local, remote)
	lAts               map[string]int64
	rAts               map[string]int64
}

func (m *merger) conflict(kind, key, kept string, other any) {
	m.conflictAt(kind, key, kept, other, 0, 0)
}

// conflictAt records what lost a both-changed decision. Whether it needs the owner depends on the rule of its kind.
func (m *merger) conflictAt(kind, key, kept string, other any, keptAt, otherAt int64) {
	m.conflictParts(kind, key, kept, other, keptAt, otherAt, nil)
}

// conflictParts is conflictAt for a value of which only some parts were in conflict.
func (m *merger) conflictParts(kind, key, kept string, other any, keptAt, otherAt int64, parts []string) {
	b, _ := json.Marshal(other)
	nth := 0
	if string(b) == "null" {
		var listed bool
		if nth, listed = m.deletion(kind, key, kept); listed {
			return
		}
	} else {
		for _, c := range m.listed() { // the remote head already lists exactly this loser: nothing new to record
			if c.Kind == kind && c.Key == key && sameLoser(c, json.RawMessage(b)) {
				return
			}
		}
	}
	e := snapshot.ConflictEntry{Kind: kind, Key: key, Kept: kept, Other: b, At: m.o.Now, KeptAt: keptAt, OtherAt: otherAt, Parts: parts, Nth: nth}
	if rk := RuleKindOf(kind, key); rk != "" {
		// Rule names the rule kind; Auto only says what the merging computer's mode was. Who counts the entry as
		// "needs you" is decided when it is read, from the reading computer's own rules.
		e.Rule = rk
		e.Auto = Mode(m.o.Rules, rk) == ModeAuto
	}
	m.out = append(m.out, e)
}

// deletion says whether a deletion that lost is listed already, and else which one of this key it is. Deletions have
// no value to tell them apart. One that is still open is the same question. One the owner answered is the same deletion
// only when it can have been made before the answer: a later one is new (DESIGN section 55.7).
func (m *merger) deletion(kind, key, kept string) (nth int, listed bool) {
	same := func(c snapshot.ConflictEntry) bool {
		return c.Kind == kind && c.Key == key && compact(c.Other) == "null"
	}
	answered := map[string]bool{}
	for _, c := range m.rDec {
		if !same(c) {
			continue
		}
		answered[EntryKey(c)] = true
		// kept "local": the head is what lacks it, and the head has the answer, so it was deleted since. Kept
		// "remote": this computer deleted it, since the answer only if its base has the answer (an entry an older
		// version answered has no generation: by the clock then).
		later := kept == "local" || (c.ResolvedGen > 0 && m.baseGen >= c.ResolvedGen) || (c.ResolvedGen == 0 && m.baseAt > c.Resolved)
		if !later {
			return 0, true
		}
		nth = max(nth, c.Nth+1)
	}
	for _, c := range m.rConf {
		if same(c) && !answered[EntryKey(c)] {
			return 0, true
		}
	}
	return nth, false
}

// decide picks the winner of two different values by change time and records the loser. Returns true when local wins.
func (m *merger) decide(kind, key string, lv, rv any) bool {
	rk := RuleKindOf(kind, key)
	ck := key
	la, ra := m.localAt(rk, ck), m.remoteAt(rk, ck)
	if m.localWinsAt(kind, key, la, ra, lv, rv) {
		m.conflictAt(kind, key, "local", rv, la, ra)
		return true
	}
	m.conflictAt(kind, key, "remote", lv, ra, la)
	return false
}

// Merge merges layer manifests. base may be nil (no common ancestor: everything is "added").
func Merge(base, local, remote *snapshot.Manifest, o Options) (*Result, error) {
	if o.MaxChunk == 0 {
		o.MaxChunk = 8 << 20
	}
	noBase := base == nil
	if base == nil {
		base = &snapshot.Manifest{}
	}
	if local == nil || remote == nil {
		return nil, fmt.Errorf("merge needs local and remote")
	}
	if local.Fam != remote.Fam {
		return nil, fmt.Errorf("the synced layer belongs to the other browser family (Firefox and Chromium profiles cannot be merged); nothing was changed")
	}
	m := &merger{o: o, newBlob: map[string][]byte{}, lAts: local.ChangedAt, rAts: remote.ChangedAt, rConf: remote.Conflicts, rDec: remote.Decided, noBase: noBase, baseV: base.V, baseGen: base.Gen, baseAt: base.CreatedAt, lCreated: local.CreatedAt, rCreated: remote.CreatedAt, fam: local.Fam, skipFile: local.SkipFile}
	// the writer stamps the merged manifest (version 2 identity) before it is committed
	out := &snapshot.Manifest{V: remote.V, Layer: remote.Layer, Files: map[string]snapshot.FileEntry{}, Fam: remote.Fam}
	if out.Fam == "" {
		out.Fam = local.Fam
	}
	if out.V == 0 {
		out.V = snapshot.VersionFor(out.Fam)
	}
	if out.Layer == "" {
		out.Layer = local.Layer
	}
	// prefs that are not synced take no part: nothing to merge, nothing to record, gone from the result
	synced := func(p map[string]any) map[string]any {
		if local.SkipPref == nil {
			return p
		}
		out := map[string]any{}
		for k, v := range p {
			if !local.SkipPref(k) {
				out[k] = v
			}
		}
		return out
	}
	out.Prefs = m.prefs(synced(base.Prefs), synced(local.Prefs), synced(remote.Prefs))
	seedPrefs(out, local, remote)
	out.Bookmarks = m.bookmarks(base.Bookmarks, local.Bookmarks, remote.Bookmarks)
	out.Extensions = m.extensions(base.Extensions, local.Extensions, remote.Extensions)
	out.ExtSchema = max(local.ExtSchema, remote.ExtSchema)
	out.Look = m.look(base.Look, local.Look, remote.Look)
	for _, k := range keysOf(local.ChangedAt, remote.ChangedAt) {
		if out.ChangedAt == nil {
			out.ChangedAt = map[string]int64{}
		}
		out.ChangedAt[k] = keptTime(k, out, local, remote)
	}
	var err error
	if out.Files, err = m.files(base.Files, local.Files, remote.Files); err != nil {
		return nil, err
	}
	out.Decided = mergeDecidedLists(base.Decided, remote.Decided, local.Decided)
	out.Conflicts = dropSkipped(DropDecided(mergeConflictLists(base.Conflicts, remote.Conflicts, local.Conflicts, m.out, o.Now, o.RemoteServerAt), out.Decided), local)
	return &Result{Manifest: out, NewBlobs: m.newBlob, New: m.out, Notes: m.notes, Renumber: m.renumber}, nil
}

const (
	maxConflicts = 500
	// Auto-resolved entries are history: they expire after autoKeepSeconds (the losing value of a file is only kept as
	// long as its entry is).
	autoKeepSeconds = 90 * 24 * 3600
	// Of a database or an add-on's stored data only the losers of the newest maxCopies merges are kept: a busy add-on
	// loses a copy with every merge, and each holds the whole file on the server.
	maxCopies = 3
)

// mergeConflictLists accumulates the recorded conflicts of both sides plus the new entries, three-way like the data:
// an entry that was in base but is gone from either side was resolved there ("Keep current" / "Use other side"), so
// it stays gone. Without that, a computer still carrying the old list put every resolved conflict back on its next
// sync. Exact duplicates are dropped and the list is capped to the newest entries.
func mergeConflictLists(base, remote, local, fresh []snapshot.ConflictEntry, now, serverAt int64) []snapshot.ConflictEntry {
	key := EntryKey
	set := func(l []snapshot.ConflictEntry) map[string]bool {
		m := map[string]bool{}
		for _, c := range l {
			m[key(c)] = true
		}
		return m
	}
	inBase, inRemote, inLocal := set(base), set(remote), set(local)
	var out []snapshot.ConflictEntry
	seen := map[string]int{}
	add := func(c snapshot.ConflictEntry) {
		k := key(c)
		if i, ok := seen[k]; ok {
			if c.Auto && !out[i].Auto { // an older agent carried the entry without the new fields
				out[i].Auto, out[i].Rule, out[i].KeptAt, out[i].OtherAt = c.Auto, c.Rule, c.KeptAt, c.OtherAt
			}
			return
		}
		seen[k] = len(out)
		out = append(out, c)
	}
	for _, l := range [][]snapshot.ConflictEntry{remote, local} {
		for _, c := range l {
			k := key(c)
			if inBase[k] && (!inRemote[k] || !inLocal[k]) {
				continue // resolved on one side since base
			}
			add(c)
		}
	}
	for _, c := range fresh {
		add(c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	// Expire old auto-resolved entries, by age only, and only when this computer's clock is plausible: not ahead of
	// the server's time for the head it merges (an entry from this merge is never dropped).
	freshKeys := map[string]bool{}
	for _, c := range fresh {
		freshKeys[key(c)] = true
	}
	if now > 0 && serverAt > 0 && now <= serverAt+7*24*3600 {
		kept := out[:0:0]
		for _, c := range out {
			exp, at := expirable(c), c.At
			if !exp || at == 0 || freshKeys[key(c)] || now-at <= autoKeepSeconds {
				kept = append(kept, c)
			}
		}
		out = kept
	}
	out = newestCopies(out, freshKeys)
	// the overall cap drops the oldest entries, never one of this merge (a first transfer can make more than the cap)
	for i := 0; len(out) > maxConflicts && i < len(out); {
		if freshKeys[key(out[i])] {
			i++
			continue
		}
		out = append(out[:i], out[i+1:]...)
	}
	return out
}

// newestCopies drops the auto-resolved losers of databases and add-on data that are older than the newest maxCopies
// merges recorded for the same thing. The files of one storage unit count as one: they are swapped together. l is
// sorted by At; entries in fresh count but always stay.
func newestCopies(l []snapshot.ConflictEntry, fresh map[string]bool) []snapshot.ConflictEntry {
	merges := map[string][]int64{} // newest first
	drop := map[int]bool{}
	for i := len(l) - 1; i >= 0; i-- {
		c := l[i]
		if c.Rule != "extension-data" && c.Rule != "database" || !expirable(c) {
			continue
		}
		thing := c.Kind + "|" + c.Key
		if id, k, ok := strings.Cut(c.Key, "/"); ok && c.Kind == "extension-file" {
			if u := snapshot.StorageUnit(k); u != "" {
				thing = c.Kind + "|" + id + "/" + u
			}
		}
		if ats := merges[thing]; len(ats) == 0 || ats[len(ats)-1] != c.At {
			if len(ats) >= maxCopies {
				drop[i] = !fresh[EntryKey(c)]
				continue
			}
			merges[thing] = append(ats, c.At)
		}
	}
	if len(drop) == 0 {
		return l
	}
	out := l[:0:0]
	for i, c := range l {
		if !drop[i] {
			out = append(out, c)
		}
	}
	return out
}

const maxDecided = 5000

// EntryKey is the identity of a conflict or a decision: kind, key and the canonical loser. Kept is NOT part of it
// (it says which computer merged, and "Use other side" flips it), so a decision matches the same loser whichever way
// round a computer recorded it. For entries with Parts only those parts of the loser count.
func EntryKey(c snapshot.ConflictEntry) string {
	return c.Kind + "\x00" + c.Key + "\x00" + loserID(c)
}

// bmIdentity are the parts that say which bookmark it is (not where it sits or when it was touched).
var bmIdentity = []string{"parent", "title", "type", "url"}

// bmIdentityOK says a bookmark entry's stored loser is a real node (not null or empty), so it can be compared by identity.
func bmIdentityOK(other []byte) bool {
	var n places.Node
	return len(other) > 0 && compact(other) != "null" && json.Unmarshal(other, &n) == nil
}

// loserID is the canonical text of the loser of an entry.
func loserID(c snapshot.ConflictEntry) string {
	if c.Nth > 0 && compact(c.Other) == "null" {
		return "null#" + strconv.Itoa(c.Nth)
	}
	if len(c.Parts) > 0 {
		if id, ok := partsID(c.Kind, c.Parts, c.Other); ok {
			return id
		}
	}
	if c.Kind == "bookmark" && len(c.Parts) == 0 && bmIdentityOK(c.Other) {
		if id, ok := partsID(c.Kind, bmIdentity, c.Other); ok {
			return id
		}
	}
	return compact(c.Other)
}

// partsID encodes only the named parts of a value (the same parts samePartsOf compares).
func partsID(kind string, parts []string, raw []byte) (string, bool) {
	ps := append([]string(nil), parts...)
	sort.Strings(ps)
	var out []any
	switch kind {
	case "bookmark":
		var x places.Node
		if json.Unmarshal(raw, &x) != nil {
			return "", false
		}
		for _, p := range ps {
			switch p {
			case "parent":
				out = append(out, p, x.Parent)
			case "title":
				out = append(out, p, x.Title)
			case "url":
				out = append(out, p, x.URL)
			case "type":
				out = append(out, p, x.Type)
			default:
				return "", false
			}
		}
	case "look":
		var x snapshot.Look
		if json.Unmarshal(raw, &x) != nil {
			return "", false
		}
		for _, p := range ps {
			switch p {
			case "icon":
				out = append(out, p, x.Avatar, string(x.AvatarData))
			case "theme":
				out = append(out, p, x.ThemeID, x.ThemeFg, x.ThemeBg)
			default:
				return "", false
			}
		}
	default:
		return "", false
	}
	b, _ := json.Marshal(out)
	return string(b), true
}

// mergeDecidedLists unites the decided entries of both sides and the base (a decision is never taken back). They never
// expire: a computer that was offline for months must not bring a decided conflict back. Only a count cap (maxDecided)
// bounds the list, and it drops the oldest decisions first, never an open entry.
func mergeDecidedLists(base, remote, local []snapshot.ConflictEntry) []snapshot.ConflictEntry {
	out := UnionDecided(remote, local, base)
	decidedAt := func(c snapshot.ConflictEntry) int64 {
		if c.Resolved > 0 {
			return c.Resolved
		}
		return c.At
	}
	sort.SliceStable(out, func(i, j int) bool { return decidedAt(out[i]) < decidedAt(out[j]) })
	if len(out) > maxDecided {
		out = out[len(out)-maxDecided:]
	}
	return out
}

// UnionDecided unites decided lists, first occurrence wins, one entry per EntryKey.
func UnionDecided(lists ...[]snapshot.ConflictEntry) []snapshot.ConflictEntry {
	var out []snapshot.ConflictEntry
	seen := map[string]bool{}
	for _, l := range lists {
		for _, c := range l {
			if k := EntryKey(c); !seen[k] {
				seen[k] = true
				out = append(out, c)
			}
		}
	}
	return out
}

// DropDecided returns the open list without every entry the owner has decided (by EntryKey) and without twins: two
// entries with one EntryKey (an old agent records the same loser with Kept flipped) count once. The input is not changed.
func DropDecided(open, decided []snapshot.ConflictEntry) []snapshot.ConflictEntry {
	dec := map[string]bool{}
	for _, c := range decided {
		dec[EntryKey(c)] = true
	}
	var out []snapshot.ConflictEntry
	for _, c := range open {
		k := EntryKey(c)
		if dec[k] {
			continue
		}
		dec[k] = true // the next twin is dropped
		out = append(out, c)
	}
	return out
}

// expirable: only entries that were auto-resolved and whose rule kind is auto by default age out. An entry that needed
// the owner (or is of a kind that asks by default) stays until it is resolved.
func expirable(c snapshot.ConflictEntry) bool {
	if !c.Auto {
		return false
	}
	return c.Rule != "" && Mode(nil, c.Rule) == ModeAuto
}

// threeWay decides one key: "none" (absent everywhere), "l", "r" or "c" (both changed).
func threeWay(bok, lok, rok, eqLR, eqLB, eqRB bool) string {
	switch {
	case !lok && !rok:
		return "none"
	case lok && rok && eqLR:
		return "l"
	case lok == bok && (!lok || eqLB):
		if !rok {
			return "none" // local unchanged, remote deleted it
		}
		return "r"
	case rok == bok && (!rok || eqRB):
		if !lok {
			return "none"
		}
		return "l"
	}
	return "c"
}

func keysOf[V any](ms ...map[string]V) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range ms {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

func jsonEq(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// ---- prefs ----

func (m *merger) prefs(b, l, r map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range keysOf(b, l, r) {
		bv, bok := b[k]
		lv, lok := l[k]
		rv, rok := r[k]
		switch threeWay(bok, lok, rok, snapshot.SamePref(k, lv, rv), snapshot.SamePref(k, lv, bv), snapshot.SamePref(k, rv, bv)) {
		case "l":
			out[k] = lv
		case "r":
			out[k] = rv
		case "c":
			switch {
			case lok && rok && !bok && m.newToBlockList(k):
				out[k] = rv // nothing to compare with: what is synced already stays (DESIGN section 118)
			case lok && !rok:
				if m.lostBefore("pref", k, lv, m.localAt("pref", k)) {
					continue // the owner decided the deletion over this very value: it stays deleted
				}
				out[k] = lv
				m.conflict("pref", k, "local", nil)
			case rok && !lok:
				if m.lostBefore("pref", k, rv, m.remoteAt("pref", k)) {
					continue
				}
				out[k] = rv
				m.conflict("pref", k, "remote", nil)
			default:
				if v, both := snapshot.MergeHistoryValue(k, lv, rv); both {
					out[k] = v
					continue
				}
				if m.decide("pref", k, lv, rv) { // both changed: the newest change wins
					out[k] = lv
				} else {
					out[k] = rv
				}
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// newToBlockList: a Chromium setting that neither the base nor, before it, any computer of the profile could have
// said anything about: this computer never synced, or its base was written by the short list. Two different values are
// then no change anybody made since, so the synced one wins quietly (the apply backs the profile up first).
func (m *merger) newToBlockList(k string) bool {
	return m.fam == snapshot.FamChromium && (m.noBase || m.baseV < snapshot.ManifestVersionChromeAll) &&
		!strings.HasPrefix(k, "foxsync.") && !policy.ChromiumFirstList(k)
}

// ---- look (icon, picker colours, browser theme: one unit, section 45) ----

// look: the icon (with a custom image) and the theme (with the picker colours that belong to it) are two groups, each
// merged on its own like any three-way value: a change on one side only is taken, the same change on both is no
// conflict, an icon changed here and a theme changed there both apply. Only when both sides changed the same group
// differently is it a real conflict: the newest change wins and the other look is kept in the list.
func (m *merger) look(b, l, r *snapshot.Look) *snapshot.Look {
	if l == nil && r == nil {
		return nil
	}
	if l == nil { // an agent without look support pushed, or nothing could be read: not a removal
		return r.Copy()
	}
	if r == nil {
		return l.Copy()
	}
	if l.Same(r) {
		return r.Copy()
	}
	if b == nil {
		b = &snapshot.Look{}
	}
	icon := func(x *snapshot.Look) string { return x.Avatar + "\x00" + string(x.AvatarData) }
	theme := func(x *snapshot.Look) string { return x.ThemeID + "\x00" + x.ThemeFg + "\x00" + x.ThemeBg }
	// winner of a real conflict, decided once for the whole look
	la, ra := m.localAt("look", ""), m.remoteAt("look", "")
	localWins := m.localWinsAt("look", "look", la, ra, l, r)
	var parts []string
	conflict := false
	group := ""
	pick := func(of func(*snapshot.Look) string) *snapshot.Look { // the side a group is taken from
		lg, rg, bg := of(l), of(r), of(b)
		switch {
		case lg == rg, lg == bg:
			return r
		case rg == bg:
			return l
		}
		conflict = true
		parts = append(parts, group)
		if localWins {
			return l
		}
		return r
	}
	group = "icon"
	ic := pick(icon)
	group = "theme"
	th := pick(theme)
	out := &snapshot.Look{Avatar: ic.Avatar, AvatarData: ic.AvatarData, ThemeID: th.ThemeID, ThemeFg: th.ThemeFg, ThemeBg: th.ThemeBg, From: th.From}
	if len(out.AvatarData) == 0 {
		out.AvatarData = nil
	}
	if conflict {
		if localWins {
			m.conflictParts("look", "look", "local", r, la, ra, parts)
		} else {
			m.conflictParts("look", "look", "remote", l, ra, la, parts)
		}
	}
	return out
}

// ---- files ----

// sameFile: the same content. Permissions never count as a change (snapshot.SameContent says why).
func sameFile(a, b snapshot.FileEntry) bool { return snapshot.SameContent(a, b) }

// laterMTime: two entries with identical content keep the newer mtime (order independent) and
// the remote side's permissions (b), so a mode alone never makes a commit.
func laterMTime(a, b snapshot.FileEntry) snapshot.FileEntry {
	a.Mode = b.Mode
	a.MTime = max(a.MTime, b.MTime)
	return a
}

// laterFile picks the winner of two different file entries: later mtime, then (for a stable,
// order-independent result) the larger chunk-id string, then local.
func laterFile(l, r snapshot.FileEntry) (winnerIsLocal bool) {
	if l.MTime != r.MTime {
		return l.MTime > r.MTime
	}
	ls, rs := strings.Join(l.Chunks, ","), strings.Join(r.Chunks, ",")
	if ls != rs {
		return ls > rs
	}
	return true
}

func (m *merger) files(b, l, r map[string]snapshot.FileEntry) (map[string]snapshot.FileEntry, error) {
	out := map[string]snapshot.FileEntry{}
	for _, k := range keysOf(b, l, r) {
		bv, bok := b[k]
		lv, lok := l[k]
		rv, rok := r[k]
		if m.skipFile != nil && m.skipFile(k) { // not synced: nothing to decide, and not listed any more
			continue
		}
		switch m.threeWayFile(k, bv, bok, lv, lok, rv, rok) {
		case "l":
			out[k] = lv
			if rok && sameFile(lv, rv) {
				out[k] = laterMTime(lv, rv)
			}
		case "r":
			out[k] = rv
		case "c":
			// a deletion the owner decided over this very content stays (a stale computer still holds the content)
			if lok && !rok && m.lostBefore("file", k, lv, m.clampL(lv.MTime)) {
				continue
			}
			if rok && !lok && m.lostBefore("file", k, rv, m.clampR(rv.MTime)) {
				continue
			}
			e, err := m.fileConflict(k, bv, bok, lv, lok, rv, rok)
			if err != nil {
				return nil, err
			}
			out[k] = e
		}
	}
	return out, nil
}

func (m *merger) fileConflict(k string, bv snapshot.FileEntry, bok bool, lv snapshot.FileEntry, lok bool, rv snapshot.FileEntry, rok bool) (snapshot.FileEntry, error) {
	switch {
	case lok && !rok:
		m.conflict("file", k, "local", nil)
		return lv, nil
	case rok && !lok:
		m.conflict("file", k, "remote", nil)
		return rv, nil
	}
	if k == permissionsDB {
		if e, ok := m.permissions(bv, bok, lv, rv); ok {
			return e, nil
		}
	}
	if k == "places.sqlite" {
		if e, ok := m.history(k, lv, rv); ok {
			return e, nil
		}
	}
	if k == "History" && m.fam == snapshot.FamChromium {
		if e, ok := m.chromeHistory(lv, rv); ok {
			return e, nil
		}
	}
	if kj := keyedJSONKind(k); kj != "" {
		if e, ok := m.keyedFile(k, kj, bv, bok, lv, rv); ok {
			return e, nil
		}
	}
	return m.opaque(k, lv, rv), nil
}

func (m *merger) opaque(k string, lv, rv snapshot.FileEntry) snapshot.FileEntry {
	if !m.lostBefore("file", k, lv, m.clampL(lv.MTime)) && m.laterF(lv, rv) {
		m.conflictAt("file", k, "local", rv, lv.MTime, rv.MTime)
		return lv
	}
	m.conflictAt("file", k, "remote", lv, rv.MTime, lv.MTime)
	return rv
}

// readFile concatenates a file entry's chunks.
func (m *merger) readFile(e snapshot.FileEntry) ([]byte, error) {
	var buf bytes.Buffer
	for _, c := range e.Chunks {
		b, err := m.o.Store.Get(c)
		if err != nil {
			return nil, err
		}
		buf.Write(b)
	}
	if int64(buf.Len()) != e.Size {
		return nil, fmt.Errorf("size mismatch reading a file entry")
	}
	return buf.Bytes(), nil
}

// putFile content-addresses new file content and returns its entry.
func (m *merger) putFile(content []byte, mode uint32, mtime int64) snapshot.FileEntry {
	e := snapshot.FileEntry{Mode: mode, MTime: mtime, Size: int64(len(content)), Chunks: []string{}}
	for off := 0; off < len(content); off += m.o.MaxChunk {
		end := min(off+m.o.MaxChunk, len(content))
		id := m.o.Store.ID(content[off:end])
		m.newBlob[id] = append([]byte(nil), content[off:end]...)
		e.Chunks = append(e.Chunks, id)
	}
	return e
}

// HealsLists says whether the merged manifest differs from the remote head in the conflict lists in a way that must be
// committed even when the content is equal: an open entry of the head is closed (the owner decided it, an old agent
// re-opened it), a decision is added to the head's decided list, or the head lists one conflict twice. Entries that are only new in the result are not
// counted (the merge reports those itself as fresh entries), so a second run without a change commits nothing.
func HealsLists(out, remote *snapshot.Manifest) bool {
	has := func(l []snapshot.ConflictEntry) map[string]bool {
		m := map[string]bool{}
		for _, c := range l {
			m[EntryKey(c)] = true
		}
		return m
	}
	open, dec := has(out.Conflicts), has(remote.Decided)
	if len(has(remote.Conflicts)) != len(remote.Conflicts) {
		return true // twins in the head (an old agent wrote one conflict twice): the merged list has each once
	}
	for _, c := range remote.Conflicts {
		if !open[EntryKey(c)] {
			return true
		}
	}
	for _, c := range out.Decided {
		if !dec[EntryKey(c)] {
			return true
		}
	}
	return false
}

// IsListedLoser says whether one of the entries lists v as the loser for kind and key.
func IsListedLoser(entries []snapshot.ConflictEntry, kind, key string, v any) bool {
	for _, c := range entries {
		if c.Kind == kind && c.Key == key && len(c.Other) > 0 && sameLoser(c, v) {
			return true
		}
	}
	return false
}
