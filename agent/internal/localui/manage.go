package localui

import (
	"context"
	"net/http"
	"path/filepath"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/discover"
	"foxsync/internal/engine"
)

// Profile management and sync settings of the local GUI (DESIGN section 20). Every route sits behind the
// same token / Host / Origin / Sec-Fetch-Site / JSON checks as the rest of /local-api, and the mutations are
// jobs. Paths from the page are only ever matched against profiles that foxsync's own discovery lists.
func (s *Server) manageRoutes(mux *http.ServeMux) {
	// the roots a new profile can go to, per browser
	s.get(mux, "/local-api/profile-roots", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		return map[string]any{"firefox": nz(e.ProfileRoots(discover.Firefox)), "waterfox": nz(e.ProfileRoots(discover.Waterfox))}, nil
	})
	type createIn struct {
		Family string `json:"family"`
		Name   string `json:"name"`
		Root   string `json:"root"`
	}
	post(s, mux, "/local-api/profiles/create", "profile-create", func(ctx context.Context, e *engine.Engine, r *http.Request, in createIn, p progress) (any, error) {
		if !validFamily(in.Family) {
			return nil, bad("choose Firefox or Waterfox")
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
		p("Unlinking " + filepath.Base(in.Path))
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
		return map[string]any{"name": res.Name, "family": res.Family, "path": res.Path, "trash": res.Trash, "ini_backup": res.IniBackup, "unlinked": res.Unlinked}, nil
	})

	// sync settings of the account (the same values the web app edits)
	s.get(mux, "/local-api/settings", func(ctx context.Context, e *engine.Engine, r *http.Request) (any, error) {
		return s.settingsView(ctx, e)
	})
	type settingsIn struct {
		PushEveryMin *int  `json:"push_every_min"`
		PollEveryMin *int  `json:"poll_every_min"`
		Paused       *bool `json:"paused"`
		// Reset lists fields to put back to the built-in default: "push_every_min", "poll_every_min".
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
		for _, f := range in.Reset {
			if f != "push_every_min" && f != "poll_every_min" {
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
}

func nz(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func (s *Server) mustBeLinkedHere(e *engine.Engine, path string) error {
	if e.Cfg.Mapping(path) == nil {
		return bad("that profile is not linked")
	}
	return nil
}

// settingsView: the account's settings (fresh from the server, else the last known copy) and the effective
// intervals with their source.
func (s *Server) settingsView(ctx context.Context, e *engine.Engine) (any, error) {
	cur := s.St.LoadSyncSettings()
	offline := false
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if sc, err := e.API.SyncConfig(cctx); err == nil {
		cur.PushEveryMin, cur.PollEveryMin, cur.Paused, cur.FetchedAt = sc.Settings.PushEveryMin, sc.Settings.PollEveryMin, sc.Settings.Paused, time.Now().UnixMilli()
		_ = s.St.SaveSyncSettings(cur)
	} else {
		offline = true
	}
	push, poll := s.St.EffectiveIntervals(e.Cfg, 0, 0)
	return map[string]any{
		"push_every_min": cur.PushEveryMin, "poll_every_min": cur.PollEveryMin, "paused": cur.Paused,
		"effective_push": push, "effective_poll": poll,
		"fetched_at": cur.FetchedAt, "offline": offline,
		"bounds":   map[string][]int{"push_every_min": {1, 240}, "poll_every_min": {1, 60}},
		"defaults": map[string]int{"push_every_min": 10, "poll_every_min": 3},
	}, nil
}
