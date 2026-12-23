package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// The look of a synced profile (DESIGN section 45): picker icon and colours plus the active browser theme, one unit
// in the common layer.

func familyLabel(f string) string {
	switch f {
	case discover.Firefox:
		return "Firefox"
	case discover.Waterfox:
		return "Waterfox"
	}
	return f
}

// profileRoot: the profile folder's root (the folder with profiles.ini and the Profile Groups store).
func profileRoot(m state.Mapping) string { return filepath.Dir(m.Path) }

// localLook reads this copy's look, relative to the base look of the common layer (nil = none yet):
//   - picker row fields this copy cannot provide (a classic profiles.ini profile) are taken from the base;
//   - a look still waiting to be written into the picker (browser was running) counts as this copy's picker row;
//   - the picker colours only change together with the theme: the browser recomputes them from its theme (and the
//     system's light/dark mode) on every start, so drift under the same theme is not a change;
//   - a base theme this browser does not have (a theme of the other browser) is not replaced by the local
//     fallback theme: that would be a change nobody made.
func (e *Engine) localLook(m state.Mapping, base *snapshot.Look) *snapshot.Look {
	out := &snapshot.Look{ThemeID: snapshot.ActiveTheme(m.Path)}
	var row *discover.LookRow
	if js := e.St.PendingLook(m.Key()); js != "" {
		var p snapshot.Look
		if json.Unmarshal([]byte(js), &p) == nil {
			row = &discover.LookRow{Avatar: p.Avatar, AvatarData: p.AvatarData, ThemeID: p.ThemeID, ThemeFg: p.ThemeFg, ThemeBg: p.ThemeBg}
			out.ThemeID = p.ThemeID // the theme is switched in the profile at once; the pending part is the picker
		}
	}
	if row == nil {
		row, _ = discover.ReadLook(profileRoot(m), m.Path)
	}
	if row != nil {
		out.Avatar, out.AvatarData, out.ThemeFg, out.ThemeBg = row.Avatar, row.AvatarData, row.ThemeFg, row.ThemeBg
		if len(out.AvatarData) == 0 {
			out.AvatarData = nil
		}
	} else if base != nil {
		out.Avatar, out.AvatarData, out.ThemeFg, out.ThemeBg = base.Avatar, base.AvatarData, base.ThemeFg, base.ThemeBg
	}
	if base != nil {
		// the theme this copy kept because it lacks the look's theme is not a change (a theme picked here later is)
		if out.ThemeID != base.ThemeID && !snapshot.HasTheme(m.Path, base.ThemeID) && out.ThemeID == e.St.PendingLook("fallback/"+m.Key()) {
			out.ThemeID = base.ThemeID
		}
		if out.ThemeID == base.ThemeID && base.ThemeFg != "" {
			out.ThemeFg, out.ThemeBg = base.ThemeFg, base.ThemeBg
		}
	}
	if out.Validate() != nil {
		return base.Copy() // something unusual in the browser's files: never push it
	}
	out.From = familyLabel(m.Family) + " on " + e.Cfg.DeviceName
	return out
}

// withLook sets the common-layer manifest's look from this copy (no-op for other layers).
func (e *Engine) withLook(m state.Mapping, man, base *snapshot.Manifest, target string) {
	if target != "common" || man == nil || isChromium(m) {
		return
	}
	var bl *snapshot.Look
	if base != nil {
		bl = base.Look
	}
	man.Look = e.localLook(m, bl)
}

// applyLook gives the closed profile m the look: the theme at once (extensions.json, prefs.js), the picker row now
// or, when a browser of that folder runs, later (recorded as pending; the daemon retries). Problems are warnings:
// a look never blocks a sync.
func (e *Engine) applyLook(m state.Mapping, l *snapshot.Look) {
	if l == nil {
		return
	}
	if l.ThemeID != "" {
		_ = e.St.SetPendingLook("fallback/"+m.Key(), "")
		if _, err := snapshot.ActivateTheme(m.Path, l.ThemeID); err != nil {
			if errors.Is(err, snapshot.ErrThemeMissing) {
				_ = e.St.SetPendingLook("fallback/"+m.Key(), snapshot.ActiveTheme(m.Path))
				e.warnf("%s: the theme of this profile's look is not available in %s; the current theme is kept", e.localName(m), familyLabel(m.Family))
			} else {
				e.warnf("%s: theme not switched: %v", e.localName(m), err)
			}
		}
	}
	js, _ := json.Marshal(l)
	_ = e.St.SetPendingLook(m.Key(), string(js))
	e.writePendingLook(m)
}

// writePendingLook writes a pending picker look when the folder's browser is closed. True when nothing is pending
// any more.
func (e *Engine) writePendingLook(m state.Mapping) bool {
	js := e.St.PendingLook(m.Key())
	if js == "" {
		return true
	}
	var l snapshot.Look
	if json.Unmarshal([]byte(js), &l) != nil {
		_ = e.St.SetPendingLook(m.Key(), "")
		return true
	}
	row := discover.LookRow{Avatar: l.Avatar, AvatarData: l.AvatarData, ThemeID: l.ThemeID, ThemeFg: l.ThemeFg, ThemeBg: l.ThemeBg}
	_, err := discover.WriteLook(profileRoot(m), m.Path, row, time.Now().UTC().Format("20060102T150405Z")+"-look")
	switch {
	case err == nil, errors.Is(err, discover.ErrNotMember):
		_ = e.St.SetPendingLook(m.Key(), "")
		return true
	case errors.Is(err, discover.ErrRootBusy):
		return false
	default:
		e.warnf("%s: profile picker icon/colours not written: %v", e.localName(m), err)
		_ = e.St.SetPendingLook(m.Key(), "")
		return true
	}
}

// WritePendingLooks: the daemon's retry of picker looks that waited for a browser to close.
func (e *Engine) WritePendingLooks() []string {
	var done []string
	for _, m := range e.Cfg.Mappings {
		if e.St.PendingLook(m.Key()) == "" {
			continue
		}
		if e.writePendingLook(m) {
			done = append(done, fmt.Sprintf("%s (%s)", e.localName(m), familyLabel(m.Family)))
		}
	}
	return done
}

// PushLookResult says what "push this look" did.
type PushLookResult struct {
	Snapshot string `json:"snapshot"`          // the new head of the common layer ("" when nothing had to change)
	Already  bool   `json:"already,omitempty"` // the synced look already is this copy's look
	Applied  bool   `json:"applied"`           // the head was applied to this copy now (closed browser)
	Queued   bool   `json:"queued,omitempty"`  // this copy is open: it takes the head when the browser closes
}

// PushLook makes this copy's look (picker icon and colours, browser theme) the look of the synced profile on every
// computer. A normal sync already publishes a look only this computer changed; this is the explicit action for the
// case the owner wants to force: whatever another computer changed meanwhile, the next version carries this look and
// is the newest change, so every computer applies it (DESIGN section 50).
func (e *Engine) PushLook(ctx context.Context, m state.Mapping) (*PushLookResult, error) {
	e, kerr := e.scoped(ctx, m.LogicalID)
	if kerr != nil {
		return nil, kerr
	}
	// the look this copy has now: a sync that merges another computer's newer look would switch it
	mine := e.localLook(m, nil)
	if mine == nil {
		return nil, errors.New("this copy's look cannot be read")
	}
	// bring this copy's own edits (the look included) and the other computers' changes together first
	pushed, err := e.PushProfile(ctx, m)
	if err != nil {
		return nil, fmt.Errorf("could not sync %s first: %w", e.localName(m), err)
	}
	seen := e.seenAfter(m, pushed)
	res := &PushLookResult{}
	for attempt := 0; attempt < 3; attempt++ {
		head, err := e.API.Head(ctx, m.LogicalID, "common")
		if err != nil {
			return nil, err
		}
		if head == "" {
			return nil, errors.New("the profile has no synced version yet")
		}
		_, _, man, err := e.LoadHeadManifest(ctx, m.LogicalID, "common", head)
		if err != nil {
			return nil, err
		}
		l := mine.Copy()
		if man.Look != nil { // what this copy cannot read itself (a profile outside a picker group) comes from the synced look
			if l.Avatar == "" && len(l.AvatarData) == 0 {
				l.Avatar, l.AvatarData = man.Look.Avatar, man.Look.AvatarData
			}
			if l.ThemeFg == "" && l.ThemeID == man.Look.ThemeID {
				l.ThemeFg, l.ThemeBg = man.Look.ThemeFg, man.Look.ThemeBg
			}
		}
		if err := l.Validate(); err != nil {
			return nil, fmt.Errorf("this copy's look cannot be pushed: %w", err)
		}
		if man.Look.Same(l) {
			res.Already = true
			return res, nil
		}
		man.Look = l
		if man.ChangedAt == nil {
			man.ChangedAt = map[string]int64{}
		}
		man.ChangedAt["look"] = time.Now().Unix() // the newest change, whatever an older base still carries
		id, err := e.commitManifest(ctx, m.LogicalID, "common", head, man)
		if err != nil {
			var ae *api.APIError
			if errors.As(err, &ae) && ae.Status == 409 && attempt < 2 {
				continue
			}
			return nil, err
		}
		res.Snapshot = id
		if in, _ := inUse(m.Path); in {
			res.Queued = true
			return res, nil
		}
		if _, err := e.RestoreProfile(ctx, m, RestoreOpts{Layers: []string{"common"}, seen: seen}); err != nil {
			var ch *ErrChanged
			if errors.As(err, &ch) {
				res.Queued = true
				return res, nil
			}
			return res, fmt.Errorf("pushed, but applying it to %s failed: %w", e.localName(m), err)
		}
		res.Applied = true
		return res, nil
	}
	return nil, &StaleError{Msg: "the remote head kept moving; try again"}
}
