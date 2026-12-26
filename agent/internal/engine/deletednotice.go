package engine

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/state"
)

// A synced profile that was deleted on the server (DESIGN section 24): the first command, daemon round or GUI
// call of this computer that notices it removes the link of every local profile that pointed to it and records
// a notice, so nothing here ever pushes to (or tries to resurrect) the deleted profile. The local browser
// profile is never touched; the owner decides later (keep it, or move it to the trash).

// deletedOnServer is what KeyFor returns for a logical profile the server no longer lists: a *DeletedError,
// after the local links to it were taken off and noted.
// NotListedError: the server lists the profile neither as live nor as deleted (yet). Temporary: nothing is unlinked.
type NotListedError struct{ ID string }

func (e *NotListedError) Error() string {
	return fmt.Sprintf("the server does not list synced profile %s yet; trying again later", e.ID)
}

// unknownProfile handles a logical profile missing from a fresh profile list. Only a profile the server reports
// as deleted (GET /api/profiles/deleted) is treated as deleted and unlinked; anything else, including a failed
// check, is a temporary *NotListedError, so a brand-new profile or a network hiccup never unlinks anything.
func (e *Engine) unknownProfile(ctx context.Context, lid string) error {
	if e.API == nil {
		return &NotListedError{ID: lid}
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	ds, err := e.API.ListDeletedProfiles(cctx)
	cancel()
	if err != nil {
		return &NotListedError{ID: lid}
	}
	for _, d := range ds {
		if d.ID == lid {
			return e.deletedOnServer(ctx, lid)
		}
	}
	return &NotListedError{ID: lid}
}

func (e *Engine) deletedOnServer(ctx context.Context, lid string) error {
	e.autoUnlinkDeleted(ctx, lid)
	return &DeletedError{ID: lid}
}

func (e *Engine) autoUnlinkDeleted(ctx context.Context, lid string) {
	if e.Cfg == nil || e.St == nil {
		return
	}
	var gone []state.Mapping
	for _, m := range e.Cfg.Mappings {
		if m.LogicalID == lid {
			gone = append(gone, m)
		}
	}
	if len(gone) == 0 {
		return
	}
	// when the server deleted it (best effort: the notice is still useful without it)
	var deletedAt int64
	if e.API != nil {
		cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		if ds, err := e.API.ListDeletedProfiles(cctx); err == nil {
			for _, d := range ds {
				if d.ID == lid {
					deletedAt = d.DeletedAt
				}
			}
		}
		cancel()
	}
	names := map[string]string{}
	if ps, err := e.LocalProfiles(); err == nil {
		for _, p := range ps {
			names[p.Path] = p.Name
		}
	}
	var dropped []state.Mapping
	if err := e.updateCfg(func(c *state.Config) error {
		dropped = dropMappingsWhere(c, func(x state.Mapping) bool { return x.LogicalID == lid })
		return nil
	}); err != nil {
		return // keep the notices out: the links are still there, the next round tries again
	}
	e.forgetMappingState(dropped)
	if e.API != nil { // the server's list of what this computer has linked, else it still shows as in sync
		cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		_ = e.ReportVariants(cctx)
		cancel()
	}
	_, _ = e.St.UpdateSetup(func(s *state.Setup) { s.Done = true }) // a set-up device with nothing linked is not a first run
	now := time.Now().UnixMilli()
	for _, m := range gone {
		ln := names[m.Path]
		if ln == "" {
			ln = filepath.Base(m.Path)
		}
		_ = e.St.AddNotice(state.DeletedNotice{LogicalID: lid, LogicalName: m.LogicalName, Path: m.Path, Family: m.Family, LocalName: ln, DeletedAt: deletedAt, DetectedAt: now})
	}
}

// ReconcileDeleted checks every linked profile against the server's profile list and unlinks those whose
// synced profile was deleted (a no-op without a server round trip when the list is fresh; network errors are
// ignored: nothing is unlinked unless the server's own list says the profile is gone). It returns how many
// links it took off.
func (e *Engine) ReconcileDeleted(ctx context.Context) int {
	if e.Cfg == nil {
		return 0
	}
	before := len(e.Cfg.Mappings)
	for _, m := range append([]state.Mapping(nil), e.Cfg.Mappings...) {
		if ctx.Err() != nil {
			break
		}
		_ = e.CheckKey(ctx, m.LogicalID)
	}
	return before - len(e.Cfg.Mappings)
}

// DeletedNotices are the open "deleted on the server" notices of this computer.
func (e *Engine) DeletedNotices() []state.DeletedNotice { return e.St.Notices() }

// DismissNotice closes a notice: "keep it as a normal profile". The local profile is untouched.
func (e *Engine) DismissNotice(id string) error {
	ok, err := e.St.DismissNotice(id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no such notice %q", id)
	}
	return nil
}

// TrashNoticeProfile is "Move to trash": the existing local delete (refused while the browser runs, the folder
// goes to the trash), then the notice is closed. A folder that is already gone just closes the notice.
func (e *Engine) TrashNoticeProfile(id string) (*DeleteResult, error) {
	n := e.St.Notice(id)
	if n == nil {
		return nil, fmt.Errorf("no such notice %q", id)
	}
	if !dirExists(n.Path) {
		return nil, e.DismissNotice(id)
	}
	res, err := e.DeleteLocalProfile(n.Path, "", false)
	if err != nil {
		return nil, err
	}
	_, _ = e.St.DismissNotice(id)
	return res, nil
}

// ServerDeleteURL is the page of the web GUI where the owner confirms deleting a synced profile from the server,
// opened with the delete dialog ready ("Requested from <this device>"). Nothing is deleted by opening it: the
// confirmation (typed name) happens there, signed in with the owner's own login, never with a device token.
func (e *Engine) ServerDeleteURL(logicalID string) string {
	q := url.Values{}
	q.Set("delete", "1")
	if e.Cfg.DeviceName != "" {
		q.Set("from", e.Cfg.DeviceName)
	}
	return strings.TrimRight(e.Cfg.Server, "/") + "/app/#/profile/" + logicalID + "?" + q.Encode()
}
