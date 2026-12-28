package localui

import (
	"bytes"
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/engine"
	"foxsync/internal/state"
)

// Profile management and sync settings of the local GUI (DESIGN section 20). Every route sits behind the
// same token / Host / Origin / Sec-Fetch-Site / JSON checks as the rest of /local-api, and the mutations are
// jobs. Paths from the page are only ever matched against profiles that foxsync's own discovery lists.
func (s *Server) manageRoutes(mux *http.ServeMux) {
	// the roots a new profile can go to, per browser
	s.get(mux, "/local-api/unreadable-browsers", func(_ context.Context, e *engine.Engine, _ *http.Request) (any, error) {
		return append([]discover.Unreadable{}, discover.UnreadableBrowsers(e.St.Env.Home, e.Cfg.ExtraRoots)...), nil
	})
	s.get(mux, "/local-api/profile-roots", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		out := map[string]any{"firefox": nz(e.ProfileRoots(discover.Firefox)), "waterfox": nz(e.ProfileRoots(discover.Waterfox))}
		for _, b := range discover.ChromiumBrowsers {
			out[b] = nz(e.ChromiumRoots(b))
		}
		return out, nil
	})
	type autoIn struct {
		Path string `json:"path"`
		On   bool   `json:"on"`
	}
	post(s, mux, "/local-api/profiles/store-auto", "profile-store-auto", func(ctx context.Context, e *engine.Engine, r *http.Request, in autoIn, p progress) (any, error) {
		m := e.Cfg.Mapping(in.Path)
		if m == nil {
			return nil, bad("this profile is not synced")
		}
		return map[string]any{}, e.SetStoreAuto(*m, in.On)
	})
	post(s, mux, "/local-api/profiles/other-history", "profile-other-history", func(ctx context.Context, e *engine.Engine, r *http.Request, in autoIn, p progress) (any, error) {
		m := e.Cfg.Mapping(in.Path)
		if m == nil {
			return nil, bad("this profile is not synced")
		}
		return map[string]any{}, e.SetOtherHistory(*m, in.On)
	})
	type createIn struct {
		Family string `json:"family"`
		Name   string `json:"name"`
		Root   string `json:"root"`
	}
	post(s, mux, "/local-api/profiles/create", "profile-create", func(ctx context.Context, e *engine.Engine, r *http.Request, in createIn, p progress) (any, error) {
		if !validFamily(in.Family) {
			return nil, bad("choose a browser")
		}
		p("Creating an empty " + in.Family + " profile")
		res, err := e.CreateEmptyProfile(in.Family, in.Name, in.Root)
		if err != nil {
			return nil, err
		}
		return map[string]any{"path": res.Path, "name": res.Name, "family": res.Family, "root": res.Root, "warnings": res.Warnings}, nil
	})
	type copyIn struct {
		LogicalID string `json:"logical_id"`
		Family    string `json:"family"`
		Name      string `json:"name"`
		Root      string `json:"root"`
	}
	post(s, mux, "/local-api/profiles/copy", "profile-copy", func(ctx context.Context, e *engine.Engine, r *http.Request, in copyIn, p progress) (any, error) {
		if !api.ValidULID(in.LogicalID) || !validFamily(in.Family) {
			return nil, bad("invalid profile or browser")
		}
		p("Copying into a new " + in.Family + " profile")
		res, err := e.CopyIntoNewProfile(ctx, in.LogicalID, in.Family, in.Name, in.Root)
		if err != nil {
			return nil, err
		}
		return map[string]any{"path": res.Path, "name": res.Name, "family": res.Family, "root": res.Root, "warnings": res.Warnings}, nil
	})
	type unlinkIn struct {
		Path string `json:"path"`
	}
	post(s, mux, "/local-api/unlink", "unlink", func(ctx context.Context, e *engine.Engine, r *http.Request, in unlinkIn, p progress) (any, error) {
		if err := s.mustBeLinkedHere(e, in.Path); err != nil {
			return nil, err
		}
		p("Stopping sync of " + filepath.Base(in.Path))
		m, err := e.Unlink(in.Path)
		if err != nil {
			return nil, err
		}
		_ = e.ReportVariants(ctx)
		return map[string]any{"path": m.Path, "logical_name": m.LogicalName}, nil
	})
	type deleteIn struct {
		Path    string `json:"path"`
		Confirm string `json:"confirm"` // must equal the profile's name
		// AlsoServer: after the local profile went to the trash, open the web app's delete page for the synced copy
		// (the owner confirms there with their own login; this local GUI never deletes anything on the server).
		AlsoServer bool `json:"also_server"`
	}
	post(s, mux, "/local-api/profiles/delete", "profile-delete", func(ctx context.Context, e *engine.Engine, r *http.Request, in deleteIn, p progress) (any, error) {
		if err := s.mustBeDiscovered(e, in.Path); err != nil {
			return nil, err
		}
		p("Moving " + filepath.Base(in.Path) + " to the trash")
		res, err := e.DeleteLocalProfile(in.Path, in.Confirm, true)
		if err != nil {
			return nil, err
		}
		_ = e.ReportVariants(ctx)
		out := map[string]any{"name": res.Name, "family": res.Family, "path": res.Path, "trash": res.Trash, "ini_backup": res.IniBackup, "store_backup": res.StoreBackup, "unlinked": res.Unlinked}
		if in.AlsoServer && res.LogicalID != "" {
			u := e.ServerDeleteURL(res.LogicalID)
			out["server_url"] = u
			out["server_opened"] = OpenBrowser(u)
		}
		return out, nil
	})

	// "deleted on the server" notices (DESIGN section 24): the computer unlinked these local profiles by itself
	s.get(mux, "/local-api/notices", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		return map[string]any{"notices": e.DeletedNotices()}, nil
	})
	type noticeIn struct {
		ID string `json:"id"`
	}
	post(s, mux, "/local-api/notices/dismiss", "notice-dismiss", func(ctx context.Context, e *engine.Engine, r *http.Request, in noticeIn, p progress) (any, error) {
		if err := e.DismissNotice(in.ID); err != nil {
			return nil, bad("%v", err)
		}
		return map[string]any{"id": in.ID}, nil
	})
	post(s, mux, "/local-api/notices/trash", "notice-trash", func(ctx context.Context, e *engine.Engine, r *http.Request, in noticeIn, p progress) (any, error) {
		n := s.St.Notice(in.ID)
		if n == nil {
			return nil, bad("no such notice")
		}
		p("Moving " + filepath.Base(n.Path) + " to the trash")
		res, err := e.TrashNoticeProfile(in.ID)
		if err != nil {
			return nil, err
		}
		if res == nil { // the folder was already gone
			return map[string]any{"name": n.LocalName, "trash": ""}, nil
		}
		_ = e.ReportVariants(ctx)
		return map[string]any{"name": res.Name, "family": res.Family, "path": res.Path, "trash": res.Trash}, nil
	})

	// stray folders: list again in profiles.ini + the group store (never done automatically)
	type registerIn struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	post(s, mux, "/local-api/profiles/register", "profile-register", func(ctx context.Context, e *engine.Engine, r *http.Request, in registerIn, p progress) (any, error) {
		if err := s.mustBeDiscovered(e, in.Path); err != nil {
			return nil, err
		}
		p("Registering " + filepath.Base(in.Path))
		res, err := e.RegisterStray(in.Path, in.Name)
		if err != nil {
			return nil, err
		}
		return map[string]any{"name": res.Name, "family": res.Family, "path": res.Path}, nil
	})
	s.get(mux, "/local-api/trash", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		return e.ListTrash()
	})
	type restoreIn struct {
		Entry string `json:"entry"`
	}
	// Making a version current is done by this device, as a new snapshot (DESIGN section 43): the server cannot do it
	// without every computer refusing the older head as a rollback.
	type useLocalIn struct {
		Profile string `json:"profile"` // local profile path
	}
	post(s, mux, "/local-api/use-local", "use-local", func(ctx context.Context, e *engine.Engine, r *http.Request, in useLocalIn, p progress) (any, error) {
		p("Making this computer's copy the current version")
		return e.UseLocal(ctx, in.Profile) // ResolveLocal: only a discovered, linked profile matches
	})
	type makeCurrentIn struct {
		Profile  string `json:"profile"` // synced profile id
		Layer    string `json:"layer"`
		Snapshot string `json:"snapshot"`
	}
	post(s, mux, "/local-api/make-current", "make-current", func(ctx context.Context, e *engine.Engine, r *http.Request, in makeCurrentIn, p progress) (any, error) {
		p("Making that version current")
		return e.MakeCurrent(ctx, in.Profile, in.Layer, in.Snapshot)
	})
	type bringBackIn struct {
		Profile string `json:"profile"` // synced profile id
		At      int64  `json:"at"`      // the moment to go back to (server time of a version)
	}
	post(s, mux, "/local-api/bring-back", "bring-back", func(ctx context.Context, e *engine.Engine, r *http.Request, in bringBackIn, p progress) (any, error) {
		p("Bringing that version back")
		return e.BringBack(ctx, in.Profile, in.At)
	})
	post(s, mux, "/local-api/trash/restore", "trash-restore", func(ctx context.Context, e *engine.Engine, r *http.Request, in restoreIn, p progress) (any, error) {
		p("Restoring " + in.Entry)
		res, err := e.RestoreTrash(ctx, in.Entry) // matches the entry names foxsync's own trash lists only
		if err != nil {
			return nil, err
		}
		return res, nil
	})
	post(s, mux, "/local-api/trash/purge", "trash-purge", func(ctx context.Context, e *engine.Engine, r *http.Request, in restoreIn, p progress) (any, error) {
		p("Deleting " + in.Entry + " for good")
		t, n, err := e.PurgeTrashEntry(in.Entry) // only an exact entry name of foxsync's own trash; the engine checks the path
		if err != nil {
			return nil, err
		}
		return map[string]any{"deleted": 1, "bytes": n, "name": t.Name}, nil
	})
	post(s, mux, "/local-api/trash/purge-all", "trash-purge-all", func(ctx context.Context, e *engine.Engine, r *http.Request, in struct{}, p progress) (any, error) {
		p("Emptying the trash")
		done, n, err := e.PurgeAllTrash()
		if err != nil && len(done) == 0 {
			return nil, err
		}
		out := map[string]any{"deleted": len(done), "bytes": n}
		if err != nil {
			out["note"] = err.Error()
		}
		return out, nil
	})

	// sync settings of the account (the same values the web app edits)
	s.get(mux, "/local-api/settings", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		return s.settingsView(ctx, e)
	})
	type settingsIn struct {
		PushEveryMin *int  `json:"push_every_min"`
		PollEveryMin *int  `json:"poll_every_min"`
		Paused       *bool `json:"paused"`
		AutoUpdate   *bool `json:"auto_update"` // the account's "install updates automatically"
		// Reset lists fields to put back to the built-in default: "push_every_min", "poll_every_min", "auto_update".
		Reset []string `json:"reset"`
	}
	post(s, mux, "/local-api/settings", "settings", func(ctx context.Context, e *engine.Engine, r *http.Request, in settingsIn, p progress) (any, error) {
		patch := map[string]any{}
		if in.PushEveryMin != nil {
			patch["push_every_min"] = *in.PushEveryMin
		}
		if in.PollEveryMin != nil {
			patch["poll_every_min"] = *in.PollEveryMin
		}
		if in.Paused != nil {
			patch["paused"] = *in.Paused
		}
		if in.AutoUpdate != nil {
			patch["auto_update"] = *in.AutoUpdate
		}
		for _, f := range in.Reset {
			if f != "push_every_min" && f != "poll_every_min" && f != "auto_update" {
				return nil, bad("unknown setting %q", f)
			}
			patch[f] = nil
		}
		if len(patch) == 0 {
			return nil, bad("nothing to change")
		}
		p("Saving the sync settings")
		if err := e.API.PutSettings(ctx, patch); err != nil {
			return nil, err
		}
		return s.settingsView(ctx, e)
	})
	// end this computer's own pause (the CLI's `foxsync resume`)
	post(s, mux, "/local-api/resume", "resume", func(ctx context.Context, e *engine.Engine, r *http.Request, in struct{}, p progress) (any, error) {
		if err := e.St.SetUserPaused(false); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})
	// this computer's own override of "install updates automatically" (stored locally, never sent to the server)
	type deviceAutoIn struct {
		Mode string `json:"mode"` // account | always | never
	}
	post(s, mux, "/local-api/settings/device-auto-update", "device-auto-update", func(ctx context.Context, e *engine.Engine, r *http.Request, in deviceAutoIn, p progress) (any, error) {
		if !state.ValidDeviceAutoUpdate(in.Mode) {
			return nil, bad("mode must be account, always or never")
		}
		p("Saving this computer's update setting")
		if err := s.St.SetDeviceAutoUpdate(in.Mode); err != nil {
			return nil, err
		}
		return s.settingsView(ctx, e)
	})
	// trash retention (this computer only; 0 / null = keep forever)
	type trashDaysIn struct {
		Days *int `json:"days"`
	}
	post(s, mux, "/local-api/settings/trash-days", "trash-days", func(ctx context.Context, e *engine.Engine, r *http.Request, in trashDaysIn, p progress) (any, error) {
		n := 0
		if in.Days != nil {
			n = *in.Days
		}
		if n < 0 || n > state.MaxTrashDays {
			return nil, bad("days must be between 1 and %d (or empty to keep the trash)", state.MaxTrashDays)
		}
		p("Saving this computer's trash setting")
		if err := s.St.SetTrashDays(n); err != nil {
			return nil, err
		}
		return s.settingsView(ctx, e)
	})
	// "Update available - Install": the same code as `foxsync update`
	post(s, mux, "/local-api/update/install", "update-install", func(ctx context.Context, e *engine.Engine, r *http.Request, in struct{}, p progress) (any, error) {
		if s.Opt.Install == nil {
			return nil, bad("installing updates is not available in this run")
		}
		p("Installing the latest release")
		var buf bytes.Buffer
		err := s.Opt.Install(ctx, &buf)
		s.updMu.Lock()
		s.updCache = nil
		s.updMu.Unlock()
		lines := []string{}
		for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				lines = append(lines, l)
			}
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"output": lines}, nil
	})
}

// pendingUpdate is the newer release the daemon (or a check) found and that is not installed yet, or nil.
func (s *Server) pendingUpdate() any {
	if p := s.St.LoadPendingUpdate(s.Opt.Version); p != nil {
		return map[string]any{"version": p.Version, "checked_at": p.CheckedAt}
	}
	return nil
}

func nz(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func (s *Server) mustBeLinkedHere(e *engine.Engine, path string) error {
	if e.Cfg.Mapping(path) == nil {
		return bad("that profile is not synced")
	}
	return nil
}

// channelView is the effective update channel with its source, plus the administrator's lock when the last look at the
// server's target found one.
func (s *Server) channelView() map[string]any {
	out := map[string]any{"name": "", "source": "", "locked": false, "text": s.St.ChannelText()}
	if n := s.St.LoadTargetNote(); n != nil {
		out["name"], out["source"] = n.Channel, n.ChannelSource
		if n.Locked {
			out["locked"], out["locked_to"] = true, n.Target
		}
	}
	return out
}

// settingsView: the account's settings (fresh from the server, else the last known copy) and the effective
// intervals with their source.
func (s *Server) settingsView(ctx context.Context, e *engine.Engine) (any, error) {
	cur := s.St.LoadSyncSettings()
	offline := false
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if sc, err := e.API.SyncConfig(cctx); err == nil {
		cur.PushEveryMin, cur.PollEveryMin, cur.Paused, cur.AutoUpdate, cur.FetchedAt = sc.Settings.PushEveryMin, sc.Settings.PollEveryMin, sc.Settings.Paused, sc.Settings.AutoUpdate, time.Now().UnixMilli()
		_ = s.St.SaveSyncSettings(cur)
	} else {
		offline = true
	}
	push, poll := s.St.EffectiveIntervals(e.Cfg, 0, 0)
	return map[string]any{
		"push_every_min": cur.PushEveryMin, "poll_every_min": cur.PollEveryMin, "paused": cur.Paused, "auto_update": cur.AutoUpdate,
		"auto_update_effective":    s.St.EffectiveAutoUpdate(e.Pol.AutoUpdateEnabled()),
		"update_channel_effective": s.channelView(), "update_pending": s.pendingUpdate(),
		"effective_push": push, "effective_poll": poll, "trash_days": s.St.TrashDays(),
		"fetched_at": cur.FetchedAt, "offline": offline,
		"bounds":   map[string][]int{"push_every_min": {1, 240}, "poll_every_min": {1, 60}},
		"defaults": map[string]any{"push_every_min": 10, "poll_every_min": 3, "auto_update": true},
	}, nil
}
