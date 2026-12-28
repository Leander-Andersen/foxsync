package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Link maps a local profile directory to a logical profile (new, or an existing id) and
// persists the mapping. The profile's browser family decides which native layer it uses.
func (e *Engine) Link(ctx context.Context, sel, newName, toID string) (*state.Mapping, error) {
	r, err := e.LinkEx(ctx, sel, newName, toID)
	if err != nil {
		return nil, err
	}
	return &r.Mapping, nil
}

// LinkResult is a link; Join is set when the local profile was never used and was filled from the synced
// profile (DESIGN section 23).
type LinkResult struct {
	Mapping state.Mapping
	Join    *JoinResult
	// A used profile linked to a synced profile that already has data gets a first transfer (DESIGN section 32).
	// Transfer is set when it ran during the link; TransferPending when the browser has the profile open (the
	// daemon runs it as soon as the browser is closed); TransferErr when it failed (the link stays, the daemon retries).
	Transfer        *TransferResult
	TransferPending bool
	TransferErr     error
}

// LinkEx is Link that also reports what happened. A never-used (empty) local profile has nothing to
// upload, so it can only follow an existing synced profile (--to): it is filled from that profile and
// linked. Empty + --new is refused.
func (e *Engine) LinkEx(ctx context.Context, sel, newName, toID string) (*LinkResult, error) {
	return e.LinkWith(ctx, sel, newName, toID, "")
}

// LinkWith is LinkEx with the intent of the first transfer for a used profile joining a synced profile that
// already has data: "adopt" (the default) or "merge" (state.TransferAdopt / TransferMerge). Linking again to the
// logical profile the directory is already linked to continues instead of failing (a retry after the browser was
// open), and may change the intent while the first transfer has not run.
func (e *Engine) LinkWith(ctx context.Context, sel, newName, toID, intent string) (*LinkResult, error) {
	if (newName == "") == (toID == "") {
		return nil, errors.New("give exactly one of --new <name> or --to <logical-id>")
	}
	if intent != "" && intent != state.TransferAdopt && intent != state.TransferMerge {
		return nil, errors.New("the first transfer is either adopt or merge")
	}
	ps, err := e.LocalProfiles()
	if err != nil {
		return nil, err
	}
	p, err := ResolveLocal(ps, sel)
	if err != nil {
		return nil, err
	}
	if !p.Exists {
		return nil, fmt.Errorf("profile directory %s does not exist", p.Path)
	}
	if cur := e.freshMapping(state.Mapping{Path: p.Path}); cur.LogicalID != "" {
		if toID == "" || cur.LogicalID != toID {
			return nil, fmt.Errorf("%s is already synced with %s (%s)", p.Path, cur.LogicalID, cur.LogicalName)
		}
		return e.continueLink(ctx, cur, intent)
	}
	// linking by hand settles an older "deleted on the server" notice about this folder, whatever comes of the link
	defer func() {
		if e.freshMapping(state.Mapping{Path: p.Path}).LogicalID != "" {
			e.settleNotices(p.Path)
		}
	}()
	m := state.Mapping{Path: p.Path, Family: p.Family}
	if toID != "" {
		if err := e.checkSameFamily(ctx, toID, p.Family); err != nil {
			return nil, err
		}
	}
	if p.Empty && newName != "" {
		return nil, fmt.Errorf("%s was never used, so there is nothing to upload as a new synced profile; link it to an existing one with --to <logical-id> (it is then filled from that profile)", p.Path)
	}
	if p.Empty {
		if in, why := inUse(p.Path); in {
			return nil, &ErrInUse{Why: why}
		}
	}
	if newName != "" {
		if _, err := e.RefreshKeys(ctx); err != nil {
			return nil, err
		}
		kid, err := e.primaryHeld()
		if err != nil {
			return nil, err
		}
		lp, err := e.API.CreateProfile(ctx, newName, kid, discover.FamilyOf(p.Family))
		if err != nil {
			return nil, err
		}
		if lp.KeyID != "" && lp.KeyID != kid {
			return nil, &KeyPinError{ProfileID: lp.ID, Name: lp.Name, Pinned: kid, Offered: lp.KeyID}
		}
		if _, err := e.St.SetProfileKeyPin(lp.ID, kid); err != nil {
			return nil, err
		}
		e.ks.mu.Lock()
		e.ks.profKey[lp.ID], e.ks.profName[lp.ID] = kid, lp.Name
		e.ks.mu.Unlock()
		m.LogicalID, m.LogicalName = lp.ID, lp.Name
	} else {
		if !api.ValidULID(toID) {
			return nil, errors.New("--to needs a logical profile id (26 characters)")
		}
		all, err := e.API.ListProfiles(ctx)
		if err != nil {
			return nil, err
		}
		for _, lp := range all {
			if lp.ID == toID {
				m.LogicalID, m.LogicalName = lp.ID, lp.Name
			}
		}
		if m.LogicalID == "" {
			return nil, fmt.Errorf("no logical profile %s on the server", toID)
		}
	}
	ctx, unlock, lerr := e.lockProfile(ctx, m)
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	if p.Empty {
		jr, err := e.JoinEmpty(ctx, m)
		if err != nil {
			return nil, err
		}
		return &LinkResult{Mapping: m, Join: jr}, nil
	}
	if toID != "" {
		if intent == "" {
			intent = state.TransferAdopt
		}
		m.FirstTransfer = intent
	}
	if err := e.updateCfg(func(c *state.Config) error { c.SetMapping(m); return nil }); err != nil {
		return nil, err
	}
	return e.startTransfer(ctx, m), nil
}

// continueLink is LinkWith for a directory that is already linked to the requested synced profile.
func (e *Engine) continueLink(ctx context.Context, cur state.Mapping, intent string) (*LinkResult, error) {
	ctx, unlock, lerr := e.lockProfile(ctx, cur)
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	if intent != "" && cur.FirstTransfer != intent {
		e.SetFirstTransfer(cur, intent)
		cur = e.freshMapping(cur)
	}
	return e.startTransfer(ctx, cur), nil
}

// startTransfer runs the first transfer of a just linked profile right away when the browser is closed. Nothing is
// pending when the synced profile has no data yet (the first push then simply uploads).
func (e *Engine) startTransfer(ctx context.Context, m state.Mapping) *LinkResult {
	r := &LinkResult{Mapping: m}
	need, err := e.NeedsFirstTransfer(ctx, m, 0)
	if err != nil {
		r.TransferErr = err
		return r
	}
	if !need {
		if m.FirstTransfer != "" {
			e.SetFirstTransfer(m, "")
			r.Mapping.FirstTransfer = ""
		}
		return r
	}
	if m.FirstTransfer == "" {
		return r // a stuck link from before intents existed: the daemon decides (merge) and logs it
	}
	tr, err := e.FirstTransfer(ctx, m, m.FirstTransfer)
	var iu *ErrInUse
	switch {
	case errors.As(err, &iu):
		r.TransferPending = true
	case func() bool { _, nk := IsNeedKey(err); return nk }():
		r.TransferPending = true // this device does not hold the profile's key yet: the daemon continues when it does
	case err != nil:
		r.TransferErr = err
	default:
		r.Transfer = tr
		r.Mapping = e.freshMapping(m)
	}
	return r
}

type SyncOutcome struct {
	Mapping  state.Mapping
	Pushed   []LayerResult
	Pulled   []PullResult
	Applied  *RestoreResult
	Note     string
	Conflict *ConflictError
	Err      error
	// tooOld: the server refuses this version's commits (DESIGN section 58); it stays the round's error whatever else
	// happened.
	tooOld error
}

// SyncProfile pushes, then pulls; the remote changes are applied only when the profile is not
// in use and the layer had no local changes since its base.
func (e *Engine) SyncProfile(ctx context.Context, m state.Mapping) SyncOutcome {
	o := e.syncProfile(ctx, m)
	if o.Err == nil && o.Conflict == nil {
		if err := e.applyPendingBookmarks(ctx, m); err != nil {
			o.Note = strings.TrimSpace(o.Note + " bookmarks: " + err.Error())
		}
	}
	if o.Err == nil && o.Conflict == nil {
		if err := e.InstallStoreItems(m); err != nil {
			o.Note = strings.TrimSpace(o.Note + " extensions: " + err.Error())
		}
	}
	if o.Err == nil && o.Conflict == nil {
		if note, err := e.AddOtherHistory(ctx, m); err != nil {
			o.Note = strings.TrimSpace(o.Note + " " + note)
		}
	}
	e.noteSync(o)
	return o
}

// NotePushed records a successful push of the daemon while the browser runs: that cycle talked to the server and
// ended without an error or conflict, so it moves both times (else "Synced hh:mm" stays at the time the browser was
// opened, for as long as it stays open).
func (e *Engine) NotePushed(m state.Mapping) {
	e.noteSync(SyncOutcome{Mapping: m})
}

// NoteRound records that a push of this profile copy went through (the command line and the app). Like the time that
// noteSync records per copy, only doctor reads it: how long something of the copy has been waiting.
func (e *Engine) NoteRound(m state.Mapping) {
	_ = e.St.SetTime("sync", m.Key(), time.Now().UnixMilli())
}

// noteSync records when this device last talked to the server ("check") and last finished a sync cycle
// without an error or conflict ("sync"); the GUI, the tray and the server's per-device "last synced" use them.
func (e *Engine) noteSync(o SyncOutcome) {
	if o.Err != nil {
		return
	}
	names := []string{"check/device"}
	if o.Conflict == nil {
		names = append(names, "sync/device")
		if o.Mapping.Path != "" {
			names = append(names, "sync/"+o.Mapping.Key())
		}
	}
	_ = e.St.SetTimes(time.Now().UnixMilli(), names...)
}

// syncProfile syncs one profile. When the browser wrote to it after it was read, nothing was applied and the round is
// done again (DESIGN section 75); after three times the next sync does it.
func (e *Engine) syncProfile(ctx context.Context, m state.Mapping) SyncOutcome {
	var sent []LayerResult
	for try := 1; ; try++ {
		out := e.syncOnce(ctx, m)
		var ch *ErrChanged
		again := errors.As(out.Err, &ch)
		for _, r := range out.Pushed {
			again = again || r.postponed
		}
		if live, _ := inUse(m.Path); again && !live && try < 3 && ctx.Err() == nil {
			sent = append(sent, out.Pushed...)
			continue
		}
		if ch != nil {
			out.Err, out.Note = out.tooOld, "remote changes downloaded, not applied yet: "+ch.Error()+"; the next sync applies them"
		}
		for i, r := range out.Pushed { // what an earlier try sent is still what this sync did
			for _, s := range slices.Backward(sent) {
				if s.Layer == r.Layer && s.Snapshot != "" && r.Snapshot == "" && r.Status != StConflict {
					s.postponed = false
					s.Detail, _, _ = strings.Cut(s.Detail, "; not applied")
					out.Pushed[i] = s
					break
				}
			}
		}
		return out
	}
}

// repairBookmarkCounts keeps the browser from throwing away bookmarks that an earlier version wrote (DESIGN section 82).
func (e *Engine) repairBookmarkCounts(m state.Mapping) {
	p := filepath.Join(m.Path, "places.sqlite")
	if _, err := os.Stat(p); err != nil || fsutil.LinkAt(m.Path, "places.sqlite") != "" {
		return
	}
	switch n, err := places.RepairCounts(p); {
	case err != nil:
		e.warnf("the bookmark counts of %s could not be checked: %v", m.Path, err)
	case n > 0:
		e.warnf("repaired %s: %d bookmarked page(s) were marked as unused, which can make the browser delete the bookmark", m.Path, n)
	}
}

func (e *Engine) syncOnce(ctx context.Context, m state.Mapping) SyncOutcome {
	out := SyncOutcome{Mapping: m}
	if !dirExists(m.Path) {
		out.Err = fmt.Errorf("profile directory %s does not exist", m.Path)
		return out
	}
	ctx, unlock, lerr := e.lockProfile(ctx, m)
	if lerr != nil {
		out.Err = lerr
		return out
	}
	defer unlock()
	ctx = withSnapshotMemo(ctx)
	if live, _ := inUse(m.Path); !live && !isChromium(m) {
		snapshot.RemoveLeftovers(m.Path)
		e.repairBookmarkCounts(m)
		n, warns := snapshot.RepairExtStorage(m.Path) // left by versions up to 0.11.0-b.7 (DESIGN sections 63 and 77)
		for _, w := range warns {
			e.warnf("%s", w)
		}
		if n > 0 {
			e.warnf("repaired the storage of %d add-on folder(s): they named another computer's add-on or were written by a newer browser, which can stop websites and add-ons from reading or saving data", n)
		}
	}
	res, err := e.PushProfile(ctx, m)
	out.Pushed = res
	var ce *ConflictError
	if errors.As(err, &ce) {
		out.Conflict = ce
		out.Note = "conflict; nothing applied locally"
		return out
	}
	// A server that refuses this version's commits (DESIGN section 58) still lets the layers without local changes be read
	// and restored; the refusal is reported after that.
	var tooOld error
	if err != nil && api.IsAgentTooOld(err) {
		tooOld, err = err, nil
		out.tooOld = tooOld
	}
	if err != nil {
		out.Err = err
		return out
	}
	var behind []string
	for _, r := range res {
		if r.Status == StBehind {
			behind = append(behind, r.Layer)
		}
	}
	if len(behind) == 0 {
		out.Err = tooOld
		return out
	}
	if out.Pulled, err = e.PullProfile(ctx, m); err != nil {
		out.Err = err
		return out
	}
	out.Err = tooOld
	if in, why := inUse(m.Path); in {
		out.Note = "remote changes downloaded (" + strings.Join(behind, ", ") + "); not applied while the profile is in use (" + why + ")"
		return out
	}
	rr, err := e.RestoreProfile(ctx, m, RestoreOpts{Layers: behind, seen: e.seenAfter(res)})
	if err != nil {
		out.Err = err
		return out
	}
	out.Applied = rr
	return out
}

// Unlink removes the mapping of a local profile (the directory and the server's logical profile are
// untouched). Needed when the logical profile was deleted on the server. The per-profile sync state
// (base/pulled) is left behind; it is keyed by logical id and path and is inert without the mapping.
func (e *Engine) Unlink(sel string) (*state.Mapping, error) {
	var m *state.Mapping
	if ps, err := e.LocalProfiles(); err == nil {
		if p, err := ResolveLocal(ps, sel); err == nil {
			m = e.Cfg.Mapping(p.Path)
		}
	}
	if m == nil { // a directory that no longer exists, or a logical id/name of a mapping
		for i := range e.Cfg.Mappings {
			c := &e.Cfg.Mappings[i]
			if c.Path == sel || c.LogicalID == sel {
				m = c
				break
			}
		}
	}
	if m == nil {
		return nil, fmt.Errorf("profile %q is not synced", sel)
	}
	gone := *m
	_, unlock, lerr := e.lockProfile(context.Background(), gone)
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	var dropped []state.Mapping
	if err := e.updateCfg(func(c *state.Config) error {
		dropped = dropMappingsWhere(c, func(x state.Mapping) bool { return x.Path == gone.Path })
		return nil
	}); err != nil {
		return nil, err
	}
	e.forgetMappingState(dropped)
	return &gone, nil
}
