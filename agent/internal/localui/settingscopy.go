package localui

import (
	"context"
	"net/http"
	"strings"

	"foxsync/internal/engine"
	"foxsync/internal/settingscopy"
)

// "Copy settings from a profile" (DESIGN section 39). Both routes sit behind the same token / Host / Origin /
// Sec-Fetch-Site / JSON checks as the rest of /local-api and run as jobs. Profile paths from the page are only ever
// matched against profiles that foxsync's own discovery lists. The preview is a dry run: it changes nothing.
func (s *Server) settingsCopyRoutes(mux *http.ServeMux) {
	type in struct {
		From       string   `json:"from"`
		To         []string `json:"to"`
		New        string   `json:"new"`
		Family     string   `json:"family"`
		Categories []string `json:"categories"`
	}
	run := func(dry bool) func(ctx context.Context, e *engine.Engine, r *http.Request, in in, p progress) (any, error) {
		return func(ctx context.Context, e *engine.Engine, r *http.Request, in in, p progress) (any, error) {
			if err := s.mustBeDiscovered(e, in.From); err != nil {
				return nil, err
			}
			for _, t := range in.To {
				if err := s.mustBeDiscovered(e, t); err != nil {
					return nil, err
				}
			}
			if in.New != "" && in.Family != "" && !validFamily(in.Family) {
				return nil, bad("choose Firefox or Waterfox")
			}
			if len(in.Categories) == 0 {
				return nil, bad("choose at least one thing to copy")
			}
			cats, err := settingscopy.ParseCategories(strings.Join(in.Categories, ","))
			if err != nil {
				return nil, bad("%v", err)
			}
			if (len(in.To) == 0) == (in.New == "") {
				return nil, bad("choose the profiles to copy into, or give a name for a new profile")
			}
			if dry {
				p("Checking what would change")
			} else {
				p("Copying settings")
			}
			res, err := e.CopySettings(ctx, engine.SettingsCopyReq{From: in.From, To: in.To, New: in.New, Family: in.Family, Categories: cats, DryRun: dry})
			if err != nil {
				return nil, err
			}
			return res, nil
		}
	}
	post(s, mux, "/local-api/settings-copy/preview", "settings-copy-preview", run(true))
	post(s, mux, "/local-api/settings-copy/apply", "settings-copy", run(false))
}
