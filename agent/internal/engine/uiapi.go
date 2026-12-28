package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/merge"
	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/prefs"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

// ---- local profile view ----

type LocalProfile struct {
	discover.Profile
	InUse     bool                `json:"in_use"`
	InUseWhy  string              `json:"in_use_why,omitempty"`
	Legacy    bool                `json:"legacy,omitempty"`
	LogicalID string              `json:"logical_id,omitempty"`
	Logical   string              `json:"logical_name,omitempty"`
	Guard     *state.GuardEntry   `json:"guard,omitempty"`
	NoDelete  string              `json:"no_delete,omitempty"`     // why there is no Delete for it (Chromium family)
	Store     *StoreStatus        `json:"store,omitempty"`         // extensions from a store (linked Chromium profiles)
	History   *OtherHistoryStatus `json:"other_history,omitempty"` // the history of other browsers (linked Chromium profiles)
}

// LocalProfileList is every discovered profile with its in-use, legacy and link state.
func (e *Engine) LocalProfileList() ([]LocalProfile, error) {
	e.FinishChromiumDeletes()
	ps, err := e.LocalProfiles()
	if err != nil {
		return nil, err
	}
	guards, _ := e.St.Guard()
	out := []LocalProfile{}
	for _, p := range ps {
		lp := LocalProfile{Profile: p, NoDelete: ChromiumKeepReason(p, ps)}
		if p.Exists {
			lp.InUse, lp.InUseWhy = discover.InUse(p.Path)
		}
		lp.Legacy = p.Family == discover.Waterfox && strings.HasSuffix(p.Path, ".68-edition-default")
		if m := e.Cfg.Mapping(p.Path); m != nil {
			lp.LogicalID, lp.Logical = m.LogicalID, m.LogicalName
			lp.Store = e.StoreStatusOf(*m)
			lp.History = e.OtherHistoryOf(*m)
		}
		if g, ok := guards[p.Path]; ok {
			g := g
			lp.Guard = &g
		}
		out = append(out, lp)
	}
	return out, nil
}

// Rename renames a logical profile on the server and in every local mapping.
func (e *Engine) Rename(ctx context.Context, lid, name string) error {
	name = strings.TrimSpace(name)
	if !api.ValidULID(lid) || name == "" || len(name) > 100 {
		return errors.New("invalid profile id or name")
	}
	if err := e.API.RenameProfile(ctx, lid, name); err != nil {
		return err
	}
	return e.updateCfg(func(c *state.Config) error {
		for i := range c.Mappings {
			if c.Mappings[i].LogicalID == lid {
				c.Mappings[i].LogicalName = name
			}
		}
		return nil
	})
}

// ---- conflicts with values ----

type ValueView struct {
	Present bool   `json:"present"`
	Text    string `json:"text,omitempty"`
	Title   string `json:"title,omitempty"`
	URL     string `json:"url,omitempty"`
	Size    int64  `json:"size,omitempty"`
	// File conflicts: modification time (unix seconds), a short prefix of the content's blob id
	// (an HMAC of the content: equal ids mean equal content), and for small text files the content.
	MTime     int64     `json:"mtime,omitempty"`
	ContentID string    `json:"content_id,omitempty"`
	Body      *string   `json:"body,omitempty"`
	Look      *LookView `json:"look,omitempty"`
}

// LookView is one side of a "look" conflict: picker icon and colours plus the browser theme (section 45).
type LookView struct {
	Avatar      string `json:"avatar"`                 // standard avatar name ("" when custom)
	AvatarImage string `json:"avatar_image,omitempty"` // data: URL of a custom avatar image
	ThemeID     string `json:"theme_id"`
	ThemeName   string `json:"theme_name"`
	ThemeFg     string `json:"theme_fg,omitempty"`
	ThemeBg     string `json:"theme_bg,omitempty"`
	From        string `json:"from,omitempty"` // "Waterfox on DESKTOP"
	Family      string `json:"family,omitempty"`
}

var builtinThemeNames = map[string]string{
	"default-theme@mozilla.org":         "System theme (automatic)",
	"firefox-compact-light@mozilla.org": "Light",
	"firefox-compact-dark@mozilla.org":  "Dark",
	"firefox-alpenglow@mozilla.org":     "Alpenglow",
}

func lookView(l *snapshot.Look, man *snapshot.Manifest) *LookView {
	if l == nil {
		return nil
	}
	v := &LookView{Avatar: l.Avatar, ThemeID: l.ThemeID, ThemeFg: l.ThemeFg, ThemeBg: l.ThemeBg, From: l.From}
	switch {
	case strings.HasPrefix(l.From, "Firefox "):
		v.Family = "firefox"
	case strings.HasPrefix(l.From, "Waterfox "):
		v.Family = "waterfox"
	}
	if len(l.AvatarData) > 0 {
		v.Avatar = ""
		mt := http.DetectContentType(l.AvatarData)
		if strings.HasPrefix(mt, "image/") && mt != "image/svg+xml" {
			v.AvatarImage = "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(l.AvatarData)
		}
	}
	v.ThemeName = builtinThemeNames[l.ThemeID]
	if v.ThemeName == "" && man != nil {
		if r := man.Extensions[l.ThemeID]; r != nil {
			var loc struct {
				Name string `json:"name"`
			}
			if raw, ok := r.Entry["defaultLocale"]; ok && json.Unmarshal(raw, &loc) == nil {
				v.ThemeName = loc.Name
			}
		}
	}
	if v.ThemeName == "" {
		v.ThemeName = l.ThemeID
	}
	return v
}

func lookText(l *LookView) string {
	if l == nil {
		return ""
	}
	icon := l.Avatar
	if icon == "" {
		icon = "custom image"
	}
	return "icon " + icon + ", theme " + l.ThemeName
}

// MaxDiffBytes: text files up to this size are sent to the GUI whole so it can show a line diff.
const MaxDiffBytes = 64 << 10

type ConflictView struct {
	ID       string    `json:"id"`
	Layer    string    `json:"layer"`
	Snapshot string    `json:"snapshot"` // head the conflict was read from (echo it to resolve)
	Kind     string    `json:"kind"`
	Key      string    `json:"key"`
	Kept     string    `json:"kept"` // local | remote: which side the merge kept
	At       int64     `json:"at"`
	Current  ValueView `json:"current"`
	Other    ValueView `json:"other"`
	CanSwap  bool      `json:"can_swap"`
	Note     string    `json:"note,omitempty"`
	// Auto: decided by the rule of its kind (RuleKind, Rule), nothing needs the owner; listed so it can be looked at
	// and swapped. KeptAt/OtherAt: when the kept and the other value were changed (unix seconds, 0 = unknown).
	Auto     bool   `json:"auto"`
	RuleKind string `json:"rule_kind,omitempty"`
	Rule     string `json:"rule,omitempty"`
	KeptAt   int64  `json:"kept_at,omitempty"`
	OtherAt  int64  `json:"other_at,omitempty"`
	// CurrentHash is a fingerprint of the whole value in use (Current.Text is cut short): an entry whose value in use
	// changed since it was shown is not resolved by "resolve all".
	CurrentHash string `json:"current_hash,omitempty"`
	// Who saved each side, when known (ConflictSources).
	CurrentFrom Source `json:"current_from"`
	OtherFrom   Source `json:"other_from"`
}

func conflictID(layer string, c snapshot.ConflictEntry) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d\x00%s\x00%s", layer, c.Kind, c.Key, c.At, c.Kept, c.Other)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func prefText(v any) string {
	b, _ := json.Marshal(v)
	s := string(b)
	if len(s) > 400 {
		s = textsafe.Cut(s, 400) + "…"
	}
	return s
}

func fileView(f snapshot.FileEntry) ValueView {
	v := ValueView{Present: true, Size: f.Size, MTime: f.MTime}
	if len(f.Chunks) > 0 && len(f.Chunks[0]) >= 12 {
		v.ContentID = f.Chunks[0][:12]
	}
	return v
}

// isText: valid UTF-8 without NUL bytes.
func isText(b []byte) bool { return utf8.Valid(b) && bytes.IndexByte(b, 0) < 0 }

// withBody attaches the content of a small text file to its view. Binary, large or unreadable
// files keep the size/mtime/id summary only.
func (e *Engine) withBody(ctx context.Context, v ValueView, f snapshot.FileEntry) ValueView {
	if !v.Present || f.Size > MaxDiffBytes || len(f.Chunks) > 1 {
		return v
	}
	var buf []byte
	for _, id := range f.Chunks {
		b, err := e.blob(ctx, id)
		if err != nil {
			return v
		}
		buf = append(buf, b...)
	}
	if int64(len(buf)) != f.Size || !isText(buf) {
		return v
	}
	s := string(buf)
	v.Body = &s
	return v
}

func nodeView(n places.Node) ValueView {
	t := n.Title
	if t == "" && n.Type == places.TypeFolder {
		t = "(untitled folder)"
	}
	return ValueView{Present: true, Title: t, URL: n.URL}
}

// swappable entries: the value can be swapped by writing a manifest entry. Not swappable: the history union (nothing
// was dropped), containers and handlers (inside a file), and the add-on file itself (its settings follow it).
func swappable(c snapshot.ConflictEntry) bool {
	switch c.Kind {
	case "pref", "file", "bookmark", "look", "extension":
		return true
	case "extension-file":
		return !strings.HasSuffix(c.Key, ".xpi")
	}
	return false
}

// entryAuto says whether this computer treats the entry as resolved automatically: it names a rule kind (an entry
// of an older agent does not, it needs the owner) and this computer's own mode for that kind is "auto". The merging
// computer's mode does not decide it: "always ask me" here must hold for what another computer merged.
func entryAuto(c snapshot.ConflictEntry, rules map[string]string) bool {
	switch c.Rule {
	case "":
		return false
	}
	return merge.Mode(rules, c.Rule) == merge.ModeAuto
}

func conflictView(layer, snap string, man *snapshot.Manifest, c snapshot.ConflictEntry, rules map[string]string) ConflictView {
	v := ConflictView{ID: conflictID(layer, c), Layer: layer, Snapshot: snap, Kind: c.Kind, Key: c.Key, Kept: c.Kept, At: c.At, CanSwap: swappable(c),
		Auto: entryAuto(c, rules), KeptAt: c.KeptAt, OtherAt: c.OtherAt, CurrentHash: currentHash(man, c)}
	if rk := merge.RuleKindOf(c.Kind, c.Key); rk != "" {
		v.RuleKind = rk
		if v.Auto {
			v.Rule = merge.RuleText(rk)
		}
	}
	null := len(c.Other) == 0 || string(c.Other) == "null"
	switch c.Kind {
	case "pref":
		if cur, ok := man.Prefs[c.Key]; ok {
			v.Current = ValueView{Present: true, Text: prefText(cur)}
		}
		if !null {
			var o any
			if json.Unmarshal(c.Other, &o) == nil {
				v.Other = ValueView{Present: true, Text: prefText(o)}
			}
		}
	case "file":
		if cur, ok := man.Files[c.Key]; ok {
			v.Current = fileView(cur)
		}
		if f, ok := c.OtherFile(); ok {
			v.Other = fileView(f)
		}
	case "look":
		if man.Look != nil {
			lv := lookView(man.Look, man)
			v.Current = ValueView{Present: true, Look: lv, Text: lookText(lv)}
		}
		if !null {
			var o snapshot.Look
			if json.Unmarshal(c.Other, &o) == nil {
				lv := lookView(&o, man)
				v.Other = ValueView{Present: true, Look: lv, Text: lookText(lv)}
			}
		}
	case "bookmark":
		if man.Bookmarks != nil {
			if n, ok := man.Bookmarks.Nodes[c.Key]; ok {
				v.Current = nodeView(n)
			}
		}
		if !null {
			var n places.Node
			if json.Unmarshal(c.Other, &n) == nil {
				v.Other = nodeView(n)
			}
		}
	case "extension":
		id, field, isField := splitExtKey(c.Key)
		if rec := man.Extensions[id]; rec != nil {
			if !isField {
				v.Current = ValueView{Present: true, Text: id}
			} else if raw, ok := rec.Entry[field]; ok {
				v.Current = ValueView{Present: true, Text: prefText(json.RawMessage(raw))}
			}
		}
		if !null {
			v.Other = ValueView{Present: true, Text: prefText(json.RawMessage(c.Other))}
		}
		v.Note = "Add-on " + id
		if isField {
			v.Note += ", setting " + field
		}
	case "extension-file":
		if cur, ok := extFile(man, c.Key); ok {
			v.Current = fileView(cur)
		}
		if f, ok := c.OtherFile(); ok {
			v.Other = fileView(f)
		}
	default:
		if !null {
			s := string(c.Other)
			if len(s) > 300 {
				s = textsafe.Cut(s, 300) + "…"
			}
			v.Other = ValueView{Present: true, Text: s}
			if f, ok := c.OtherFile(); ok {
				v.Other = fileView(f)
			}
		}
		v.Note = "This kind of conflict cannot be swapped from here. You can dismiss it; the version foxsync kept stays."
	}
	return v
}

// LogicalLayers lists the layers of a logical profile that exist on this device (common plus the
// families of its local variants) in display order.
func (e *Engine) logicalLayers(lid string) []string {
	out := []string{"common"}
	seen := map[string]bool{}
	for _, m := range e.Cfg.Mappings {
		if m.LogicalID == lid && !seen[m.Family] {
			seen[m.Family] = true
			out = append(out, m.Family)
		}
	}
	return out
}

// AllLayers: every layer name, in display order.
func (e *Engine) allLayers() []string {
	return append([]string{"common", discover.Firefox, discover.Waterfox}, discover.ChromiumBrowsers...)
}

// Conflicts returns every recorded conflict of a logical profile, with decrypted values.
func (e *Engine) Conflicts(ctx context.Context, lid string) ([]ConflictView, error) {
	e, kerr := e.scoped(ctx, lid)
	if kerr != nil {
		return nil, kerr
	}
	out := []ConflictView{}
	rules := e.St.LoadConflictRules()
	layers := e.allLayers()[:3]
	if e.ProfileFamily(ctx, lid) == discover.FamilyChromium {
		layers = append([]string{"common"}, discover.ChromiumBrowsers...)
	}
	for _, layer := range layers {
		head, err := e.API.Head(ctx, lid, layer)
		if err != nil {
			return nil, err
		}
		if head == "" {
			continue
		}
		_, _, man, err := e.LoadHeadManifest(ctx, lid, layer, head)
		if err != nil {
			return nil, err
		}
		broken, _ := e.oldUnits(ctx, layer, man, func(string) bool { return true }) // a failed download: resolving looks again
		for _, c := range merge.DropDecided(man.Conflicts, man.Decided) {           // an entry the owner decided stays hidden, whatever an old agent re-opened; twins count once
			if c.Decided() {
				continue // a decision of the owner, kept only to remember the loser (DESIGN section 55)
			}
			cv := conflictView(layer, head, man, c, rules)
			if broken[cv.ID] {
				cv.CanSwap, cv.Note = false, incompleteOther
			}
			if c.Kind == "file" {
				if cur, ok := man.Files[c.Key]; ok {
					cv.Current = e.withBody(ctx, cv.Current, cur)
				}
				if f, ok := c.OtherFile(); ok {
					cv.Other = e.withBody(ctx, cv.Other, f)
				}
			}
			out = append(out, cv)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out, nil
}

type ResolveResult struct {
	Resolved  int      `json:"resolved"`
	Snapshot  string   `json:"snapshot"`
	AppliedTo []string `json:"applied_to"` // local profiles updated now
	Queued    []string `json:"queued"`     // local profiles in use: they take the change when closed
	ids       []string // the conflict ids this commit decided
}

// ResolveConflicts resolves conflicts of one layer, each with its own action (picks: conflict id -> action). "keep_other"
// ("Use other side") swaps the other side's value in (prefs, bookmarks, files, look); "keep_current" ("Keep current")
// keeps the value in use. Either way the entry leaves the list, all picks in one commit. The change is committed as a new
// snapshot on top of the head (so every device gets it), then applied to the local variants that are
// closed. Variants that are open take it when their browser closes (the daemon's normal flow).
// headEcho must be the snapshot the conflicts were read from.
func (e *Engine) ResolveConflicts(ctx context.Context, lid, layer, headEcho string, picks map[string]string) (*ResolveResult, error) {
	return e.resolveConflicts(ctx, lid, layer, headEcho, picks, nil)
}

// resolveConflicts: with shown (conflict id -> CurrentHash as listed), an entry whose value in use is another one by now
// is left as it is.
func (e *Engine) resolveConflicts(ctx context.Context, lid, layer, headEcho string, picks, shown map[string]string) (*ResolveResult, error) {
	e, kerr := e.scoped(ctx, lid)
	if kerr != nil {
		return nil, kerr
	}
	if !api.ValidULID(lid) || !api.ValidULID(headEcho) {
		return nil, errors.New("invalid ids")
	}
	if layer != "common" && discover.FamilyOf(layer) == "" {
		return nil, errors.New("invalid layer")
	}
	for _, action := range picks {
		if action != "keep_other" && action != "keep_current" {
			return nil, errors.New("action must be keep_other or keep_current")
		}
	}
	if len(picks) == 0 {
		return nil, errors.New("no conflicts selected")
	}
	head, err := e.API.Head(ctx, lid, layer)
	if err != nil {
		return nil, err
	}
	if head != headEcho {
		return nil, &StaleError{Msg: "the history of this layer changed since you opened this page; reload and try again"}
	}
	var closed, open []state.Mapping
	for _, m := range e.Cfg.Mappings {
		if m.LogicalID != lid || (layer != "common" && layer != m.Family) {
			continue
		}
		if in, _ := inUse(m.Path); in {
			open = append(open, m)
		} else {
			closed = append(closed, m)
		}
	}
	// bring local edits of the closed variants into the head first, so applying the new head cannot lose them
	seen := map[string]*seenProfile{}
	for _, m := range closed {
		pushed, err := e.PushProfile(ctx, m)
		if err != nil {
			return nil, fmt.Errorf("could not sync %s before resolving: %w", e.localName(m), err)
		}
		seen[m.Path] = e.seenAfter(pushed)
	}
	for attempt := 0; attempt < 3; attempt++ {
		if head, err = e.API.Head(ctx, lid, layer); err != nil {
			return nil, err
		}
		_, _, man, err := e.LoadHeadManifest(ctx, lid, layer, head)
		if err != nil {
			return nil, err
		}
		picks := unitPicks(layer, man.Conflicts, picks) // a storage unit is decided as a whole
		broken, err := e.oldUnits(ctx, layer, man, func(id string) bool { return picks[id] == "keep_other" })
		if err != nil {
			return nil, err
		}
		var stay map[string]bool // parts of a unit of which another part is not what was shown
		if shown != nil {
			stay = movedUnits(layer, man.Conflicts, picks, func(c snapshot.ConflictEntry) bool { return currentHash(man, c) != shown[conflictID(layer, c)] })
		}
		var keep, decided []snapshot.ConflictEntry
		n := 0
		now := time.Now().Unix()
		// twins of a picked entry (an old agent records the same loser again with Kept or At different) go with it
		picked := map[string]bool{}
		for _, c := range man.Conflicts {
			if _, ok := picks[conflictID(layer, c)]; ok {
				picked[merge.EntryKey(c)] = true
			}
		}
		var ids []string
		for _, c := range man.Conflicts {
			action, ok := picks[conflictID(layer, c)]
			if ok && shown != nil && (stay[conflictID(layer, c)] || currentHash(man, c) != shown[conflictID(layer, c)]) {
				keep = append(keep, c)
				continue
			}
			if !ok {
				if !picked[merge.EntryKey(c)] {
					keep = append(keep, c)
				}
				continue
			}
			ids = append(ids, conflictID(layer, c)) // before a swap changes what the id covers
			var prev json.RawMessage
			var hasPrev bool
			if action == "keep_other" {
				if !swappable(c) {
					return nil, fmt.Errorf("%s conflicts cannot be swapped from here; keep the current value instead", c.Kind)
				}
				if broken[conflictID(layer, c)] {
					return nil, fmt.Errorf("%s: %s", c.Key, incompleteOther)
				}
				prev, hasPrev = currentValue(man, c)
				swap := func() error { return swapIn(man, c) }
				if c.Kind == "file" && c.Key == permissionsDB && len(c.Parts) > 0 { // only the rows in question
					swap = func() error { return e.swapPermissions(ctx, man, c) }
				}
				if err := swap(); err != nil {
					return nil, err
				}
				stampSwapped(man, c)
			}
			// The entry moves to the manifest's decided list (DESIGN section 55): a computer that still holds the value that lost
			// must not be able to record the same conflict again. After a swap the loser is the value that was in use.
			if hasPrev {
				c.Kept = map[string]string{"local": "remote", "remote": "local"}[c.Kept]
				c.Other, c.KeptAt, c.OtherAt = prev, c.OtherAt, c.KeptAt
			}
			c.Resolved, c.ResolvedAction, c.ResolvedBy = now, action, e.Cfg.DeviceID
			c.ResolvedGen = man.Gen + 1 // the commit below is at least this
			decided = append(decided, c)
			n++
		}
		if n == 0 {
			return nil, &StaleError{Msg: "those conflicts are already resolved"}
		}
		if man.Bookmarks != nil && slices.ContainsFunc(decided, func(c snapshot.ConflictEntry) bool { return c.Kind == "bookmark" }) {
			// only after every pick: one swap may remove a folder another one fills, or two may move folders into each other
			merge.FixTree(man.Bookmarks)
		}
		swapUnits(man, decided)
		man.Decided = merge.UnionDecided(man.Decided, decided)
		man.Conflicts = merge.DropDecided(keep, man.Decided)
		id, err := e.commitManifest(ctx, lid, layer, head, man)
		if err != nil {
			var ae *api.APIError
			if errors.As(err, &ae) && ae.Status == 409 {
				continue
			}
			return nil, err
		}
		res := &ResolveResult{Resolved: n, Snapshot: id, AppliedTo: []string{}, Queued: []string{}, ids: ids}
		for _, m := range open {
			res.Queued = append(res.Queued, e.localName(m))
		}
		for _, m := range closed {
			if _, err := e.RestoreProfile(ctx, m, RestoreOpts{Layers: []string{layer}, seen: seen[m.Path]}); err != nil {
				var iu *ErrInUse
				var ch *ErrChanged
				if errors.As(err, &iu) || errors.As(err, &ch) { // opened meanwhile
					res.Queued = append(res.Queued, e.localName(m))
					continue
				}
				return res, fmt.Errorf("resolved on the server, but applying it to %s failed: %w", e.localName(m), err)
			}
			res.AppliedTo = append(res.AppliedTo, e.localName(m))
		}
		return res, nil
	}
	return nil, &StaleError{Msg: "the remote head kept moving; try again"}
}

// currentValue is the value the merged manifest holds for a conflict's key, in the same encoding the entry's Other uses
// ("null" = absent), taken before a swap replaces it. ok is false for kinds where it cannot be told from here: the
// hidden decision then keeps the original loser.
func currentValue(man *snapshot.Manifest, c snapshot.ConflictEntry) (json.RawMessage, bool) {
	enc := func(v any) (json.RawMessage, bool) {
		b, err := json.Marshal(v)
		return b, err == nil
	}
	switch c.Kind {
	case "pref":
		v, ok := man.Prefs[c.Key]
		if !ok {
			return json.RawMessage("null"), true
		}
		return enc(v)
	case "look":
		if man.Look == nil {
			return json.RawMessage("null"), true
		}
		return enc(man.Look)
	case "bookmark":
		if man.Bookmarks == nil {
			return json.RawMessage("null"), true
		}
		n, ok := man.Bookmarks.Nodes[c.Key]
		if !ok {
			return json.RawMessage("null"), true
		}
		return enc(n)
	case "file":
		f, ok := man.Files[c.Key]
		if !ok {
			return json.RawMessage("null"), true
		}
		return enc(f)
	case "extension":
		id, field, isField := splitExtKey(c.Key)
		rec := man.Extensions[id]
		if rec == nil {
			return json.RawMessage("null"), true
		}
		if !isField {
			return enc(rec)
		}
		v, ok := rec.Entry[field]
		if !ok {
			return json.RawMessage("null"), true
		}
		return append(json.RawMessage(nil), v...), true
	case "extension-file":
		f, ok := extFile(man, c.Key)
		if !ok {
			return json.RawMessage("null"), true
		}
		return enc(f)
	}
	return nil, false
}

// currentHash fingerprints the value in use. Times a sync touches by itself are left out, and of a whole add-on only
// its registration counts, not its data.
func currentHash(man *snapshot.Manifest, c snapshot.ConflictEntry) string {
	raw, ok := currentValue(man, c)
	if !ok {
		return ""
	}
	if string(raw) != "null" {
		switch c.Kind {
		case "file", "extension-file":
			var f snapshot.FileEntry
			if json.Unmarshal(raw, &f) == nil {
				f.MTime = 0
				raw, _ = json.Marshal(f)
			}
		case "bookmark":
			var n places.Node
			if json.Unmarshal(raw, &n) == nil {
				n.Modified = 0
				raw, _ = json.Marshal(n)
			}
		case "extension":
			if id, _, isField := splitExtKey(c.Key); !isField && man.Extensions[id] != nil {
				raw, _ = json.Marshal(man.Extensions[id].Entry)
			}
		}
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:8])
}

// StaleError: the user's view is out of date (HTTP 409 in the GUI).
type StaleError struct{ Msg string }

func (s *StaleError) Error() string { return s.Msg }

func swapIn(man *snapshot.Manifest, c snapshot.ConflictEntry) error {
	null := len(c.Other) == 0 || string(c.Other) == "null"
	switch c.Kind {
	case "look":
		if null {
			return nil
		}
		var o snapshot.Look
		if err := json.Unmarshal(c.Other, &o); err != nil {
			return err
		}
		if err := o.Validate(); err != nil {
			return err
		}
		if man.Look != nil && len(c.Parts) > 0 { // only the group both sides changed; the other half stays as merged
			n := man.Look.Copy()
			for _, p := range c.Parts {
				switch p {
				case "icon":
					n.Avatar, n.AvatarData = o.Avatar, o.AvatarData
				case "theme":
					n.ThemeID, n.ThemeFg, n.ThemeBg, n.From = o.ThemeID, o.ThemeFg, o.ThemeBg, o.From
				}
			}
			if len(n.AvatarData) == 0 {
				n.AvatarData = nil
			}
			o = *n
		}
		man.Look = &o
	case "pref":
		if null {
			delete(man.Prefs, c.Key)
			return nil
		}
		var v any
		if err := json.Unmarshal(c.Other, &v); err != nil {
			return err
		}
		nv, err := prefs.Normalise(v)
		if err != nil {
			return err
		}
		if man.Prefs == nil {
			man.Prefs = map[string]any{}
		}
		man.Prefs[c.Key] = nv
	case "extension":
		id, field, isField := splitExtKey(c.Key)
		rec := man.Extensions[id]
		switch {
		case !isField && null: // the add-on was removed on the other side
			delete(man.Extensions, id)
		case !isField:
			return errors.New("that add-on cannot be swapped from here")
		case rec == nil:
			return errors.New("that add-on is no longer in the profile")
		case null:
			nr := *rec
			nr.Entry = map[string]json.RawMessage{}
			for k, v := range rec.Entry {
				if k != field {
					nr.Entry[k] = v
				}
			}
			man.Extensions[id] = &nr
		default:
			nr := *rec
			nr.Entry = map[string]json.RawMessage{}
			for k, v := range rec.Entry {
				nr.Entry[k] = v
			}
			nr.Entry[field] = append(json.RawMessage(nil), c.Other...)
			man.Extensions[id] = &nr
		}
	case "extension-file":
		id, rest, ok := strings.Cut(c.Key, "/")
		rec := man.Extensions[id]
		if !ok || rec == nil {
			return errors.New("that add-on is no longer in the profile")
		}
		nr := *rec
		nr.Storage = map[string]snapshot.FileEntry{}
		for k, v := range rec.Storage {
			nr.Storage[k] = v
		}
		if null {
			delete(nr.Storage, rest)
		} else {
			f, ok := c.OtherFile()
			if !ok {
				return errors.New("the other version of that file is no longer available")
			}
			f.MTime = time.Now().Unix() // a swapped file is the newest version of it
			nr.Storage[rest] = f
		}
		man.Extensions[id] = &nr
	case "file":
		if null {
			delete(man.Files, c.Key)
			return nil
		}
		f, ok := c.OtherFile()
		if !ok {
			return errors.New("the other version of that file is no longer available")
		}
		f.MTime = time.Now().Unix()
		man.Files[c.Key] = f
	case "bookmark":
		if man.Bookmarks == nil {
			man.Bookmarks = &places.Tree{Nodes: map[string]places.Node{}}
		}
		t := *man.Bookmarks
		t.Nodes = map[string]places.Node{}
		for k, v := range man.Bookmarks.Nodes {
			t.Nodes[k] = v
		}
		if null {
			delete(t.Nodes, c.Key)
			if !places.RootGUIDs[c.Key] {
				tomb := map[string]int64{}
				for k, v := range t.Tombstones {
					tomb[k] = v
				}
				tomb[c.Key] = time.Now().Unix() * 1_000_000
				t.Tombstones = tomb
			}
		} else {
			var n places.Node
			if err := json.Unmarshal(c.Other, &n); err != nil {
				return err
			}
			if cur, ok := man.Bookmarks.Nodes[c.Key]; ok && len(c.Parts) > 0 { // only the parts both sides changed
				for _, p := range c.Parts {
					switch p {
					case "parent":
						cur.Parent = n.Parent
					case "title":
						cur.Title = n.Title
					case "url":
						cur.URL = n.URL
					case "type":
						cur.Type = n.Type
					}
				}
				n = cur
			}
			n.Modified = time.Now().UnixMicro()
			t.Nodes[c.Key] = n
			if _, ok := t.Tombstones[c.Key]; ok {
				tomb := map[string]int64{}
				for k, v := range t.Tombstones {
					if k != c.Key {
						tomb[k] = v
					}
				}
				t.Tombstones = tomb
			}
		}
		man.Bookmarks = &t
	}
	return nil
}

// commitManifest uploads a manifest (every chunk it references already is on the server) and commits it on top of parent.
func (e *Engine) commitManifest(ctx context.Context, lid, layer, parent string, man *snapshot.Manifest) (string, error) {
	_, _, parentM, err := e.LoadManifest(ctx, lid, layer, parent)
	if err != nil {
		return "", err
	}
	up, err := e.carryFrozen(ctx, man, parentM)
	if err != nil {
		return "", err
	}
	e.stamp(up, lid, layer, parent, man.Gen) // man was read from parent: its generation is the parent's
	raw, err := up.Marshal()
	if err != nil {
		return "", err
	}
	manID := e.Keys.BlobID(raw)
	missing, err := e.API.BlobsMissing(ctx, append(up.Blobs(), manID))
	if err != nil {
		return "", err
	}
	if len(missing) > 0 {
		for id := range missing {
			if id != manID {
				return "", errors.New("a file the new version needs is missing on the server")
			}
		}
		ct, err := e.sealManifest(raw)
		if err != nil {
			return "", err
		}
		if err := e.API.PutBlob(ctx, manID, ct); err != nil {
			return "", err
		}
	}
	id, err := e.commit(ctx, lid, layer, api.CommitReq{Base: &parent, ManifestBlob: manID, Size: up.Size(), Blobs: append(up.Blobs(), manID)})
	if err == nil {
		e.noteCommitted(lid, layer, up)
	}
	return id, err
}

// ---- content summary ----

type PrefRow struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type BookmarkNode struct {
	GUID     string          `json:"guid"`
	Title    string          `json:"title"`
	URL      string          `json:"url,omitempty"`
	Folder   bool            `json:"folder"`
	Children []*BookmarkNode `json:"children,omitempty"`
}

type ExtRow struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Layer   string `json:"layer"`
	Why     string `json:"why"`
	Active  bool   `json:"active"`
	// XPISize and StorageSize: what the extension weighs in this layer (bytes), PF-3.
	XPISize     int64 `json:"xpi_size"`
	StorageSize int64 `json:"storage_size"`
}

type FileRow struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type LayerContent struct {
	Layer         string          `json:"layer"`
	Snapshot      string          `json:"snapshot"`
	CreatedAt     int64           `json:"created_at"`
	Size          int64           `json:"size"`
	PrefCount     int             `json:"pref_count"`
	Prefs         []PrefRow       `json:"prefs"`
	Bookmarks     []*BookmarkNode `json:"bookmarks"`
	BookmarkCount int             `json:"bookmark_count"`
	FolderCount   int             `json:"folder_count"`
	Extensions    []ExtRow        `json:"extensions"`
	Files         []FileRow       `json:"files"`
}

func rawString(m map[string]json.RawMessage, k string) string {
	var s string
	_ = json.Unmarshal(m[k], &s)
	return s
}

// Content summarises what a snapshot (default: the layer's head) holds, with decrypted values.
func (e *Engine) Content(ctx context.Context, lid, layer, snap string) (*LayerContent, error) {
	e, kerr := e.scoped(ctx, lid)
	if kerr != nil {
		return nil, kerr
	}
	headRead := snap == ""
	if snap == "" {
		var err error
		if snap, err = e.API.Head(ctx, lid, layer); err != nil {
			return nil, err
		}
		if snap == "" {
			return &LayerContent{Layer: layer, Prefs: []PrefRow{}, Bookmarks: []*BookmarkNode{}, Extensions: []ExtRow{}, Files: []FileRow{}}, nil
		}
	}
	load := e.LoadManifest
	if headRead {
		load = e.LoadHeadManifest
	}
	s, _, man, err := load(ctx, lid, layer, snap)
	if err != nil {
		return nil, err
	}
	if s.ProfileID != lid || s.Layer != layer {
		return nil, errors.New("that snapshot does not belong to this layer")
	}
	c := &LayerContent{Layer: layer, Snapshot: snap, CreatedAt: s.CreatedAt, Size: man.Size(), PrefCount: len(man.Prefs),
		Prefs: []PrefRow{}, Bookmarks: []*BookmarkNode{}, Extensions: []ExtRow{}, Files: []FileRow{}}
	names := make([]string, 0, len(man.Prefs))
	for n := range man.Prefs {
		if isStorePref(n) || snapshot.IsSitePref(n) || snapshot.IsHistoryPref(n) {
			c.PrefCount--
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		c.Prefs = append(c.Prefs, PrefRow{Name: n, Value: prefText(man.Prefs[n])})
	}
	if t := man.Bookmarks; t != nil {
		c.BookmarkCount, c.FolderCount = t.Counts()
		var build func(g string, depth int) *BookmarkNode
		build = func(g string, depth int) *BookmarkNode {
			n := t.Nodes[g]
			b := &BookmarkNode{GUID: g, Title: n.Title, URL: n.URL, Folder: n.Type == places.TypeFolder}
			if b.Title == "" {
				b.Title = n.URL
			}
			if b.Folder && depth < 12 {
				for _, ch := range t.Children(g) {
					if t.Nodes[ch].Type == places.TypeSeparator {
						continue
					}
					b.Children = append(b.Children, build(ch, depth+1))
				}
			}
			return b
		}
		for _, root := range t.Children("root________") {
			c.Bookmarks = append(c.Bookmarks, build(root, 0))
		}
		if len(c.Bookmarks) == 0 { // a tree without the root row (synthetic data): list the top-level folders
			for g, n := range t.Nodes {
				if n.Parent == "" && !places.RootGUIDs[g] {
					c.Bookmarks = append(c.Bookmarks, build(g, 0))
				}
			}
		}
	}
	for id, r := range man.Extensions {
		row := ExtRow{ID: id, Name: id, Layer: layer}
		var ent = r.Entry
		row.Version = rawString(ent, "version")
		var dl struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(ent["defaultLocale"], &dl) == nil && dl.Name != "" {
			row.Name = dl.Name
		}
		var active bool
		_ = json.Unmarshal(ent["active"], &active)
		row.Active = active
		sz := extSize(id, r)
		row.XPISize, row.StorageSize = sz.XPI, sz.Storage
		if layer == "common" {
			row.Why = "Works in both Firefox and Waterfox, so it follows the profile in either browser."
		} else if e.Pol.ClassifyExt(id).Target == policy.Native {
			row.Why = "A policy rule keeps it with " + layer + " only."
		} else {
			row.Why = "Its manifest does not cover every browser version foxsync knows, so it stays with " + layer + " only."
		}
		c.Extensions = append(c.Extensions, row)
	}
	sort.Slice(c.Extensions, func(i, j int) bool {
		return strings.ToLower(c.Extensions[i].Name) < strings.ToLower(c.Extensions[j].Name)
	})
	paths := make([]string, 0, len(man.Files))
	for p := range man.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		c.Files = append(c.Files, FileRow{Path: p, Size: man.Files[p].Size})
	}
	return c, nil
}

// splitExtKey: "extension:<id>#<field>" (one setting of an add-on) or "<id>" (the add-on itself).
func splitExtKey(key string) (id, field string, isField bool) {
	if rest, ok := strings.CutPrefix(key, "extension:"); ok {
		id, field, _ = strings.Cut(rest, "#")
		return id, field, true
	}
	return key, "", false
}

// extFile finds the file entry an "extension-file" conflict key points at (id/<storage key>).
func extFile(man *snapshot.Manifest, key string) (snapshot.FileEntry, bool) {
	id, rest, ok := strings.Cut(key, "/")
	if !ok {
		if strings.HasSuffix(key, ".xpi") {
			if r := man.Extensions[strings.TrimSuffix(key, ".xpi")]; r != nil && r.XPI != nil {
				return *r.XPI, true
			}
		}
		return snapshot.FileEntry{}, false
	}
	if r := man.Extensions[id]; r != nil {
		f, ok := r.Storage[rest]
		return f, ok
	}
	return snapshot.FileEntry{}, false
}

// stampSwapped dates a swapped value as the newest change, so that a computer that still merges against an older base
// does not put the replaced value back.
func stampSwapped(man *snapshot.Manifest, c snapshot.ConflictEntry) {
	var key string
	switch c.Kind {
	case "pref":
		key = "pref:" + c.Key
	case "extension":
		id, _, _ := splitExtKey(c.Key)
		key = "extension:" + id
	case "extension-file":
		id, _, _ := strings.Cut(c.Key, "/")
		key = "extension:" + id
	case "look":
		key = "look"
	default:
		return
	}
	if man.ChangedAt == nil {
		man.ChangedAt = map[string]int64{}
	}
	man.ChangedAt[key] = time.Now().Unix()
}
