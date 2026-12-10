package engine

import (
	"context"
	"errors"

	"foxsync/internal/discover"
	"foxsync/internal/settingscopy"
)

// SettingsCopyReq: copy settings and layout from the local profile From (anything ResolveLocal accepts) into the
// profiles To, or into a new profile called New (of browser Family, default the source's). Categories empty = the
// defaults (everything but extensions). DESIGN section 39.
type SettingsCopyReq struct {
	From       string
	To         []string
	New        string
	Family     string
	Categories []settingscopy.Category
	DryRun     bool
}

type NewProfileOut struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	Family string `json:"family"`
}

type SettingsCopyResult struct {
	*settingscopy.Result
	NewProfile *NewProfileOut `json:"new_profile,omitempty"`
}

// CopySettings plans (DryRun) or does the copy. Targets are locked like any other write to a profile; the files it
// replaces are saved first in the state dir's backups folder (see Result.Targets[].Backup).
func (e *Engine) CopySettings(ctx context.Context, rq SettingsCopyReq) (*SettingsCopyResult, error) {
	cats := rq.Categories
	if len(cats) == 0 {
		cats = settingscopy.DefaultCategories
	}
	if (len(rq.To) == 0) == (rq.New == "") {
		return nil, errors.New("give either the profiles to copy into or the name of a new profile")
	}
	ps, err := e.LocalProfiles()
	if err != nil {
		return nil, err
	}
	sp, err := ResolveLocal(ps, rq.From)
	if err != nil {
		return nil, err
	}
	src := settingscopy.Profile{Path: sp.Path, Family: sp.Family, Version: sp.LastVersion}
	if err := settingscopy.CheckSource(src, nil); err != nil {
		return nil, err
	}
	var targets []settingscopy.Profile
	out := &SettingsCopyResult{}
	if rq.New != "" {
		fam := rq.Family
		if fam == "" {
			fam = sp.Family
		}
		name, err := validProfileName(rq.New)
		if err != nil {
			return nil, err
		}
		if fam != discover.Firefox && fam != discover.Waterfox {
			return nil, errors.New("the browser must be firefox or waterfox (settings are not copied between Chromium-family browsers yet)")
		}
		t := settingscopy.Profile{Path: "(new profile) " + name, Family: fam, New: true}
		if !rq.DryRun {
			root, err := e.KnownRoot(fam, "")
			if err != nil {
				return nil, err
			}
			if err := rootGuard(root, fam); err != nil {
				return nil, err
			}
			if _, err := settingscopy.Run(src, []settingscopy.Profile{t}, settingscopy.Options{Categories: cats, DryRun: true}); err != nil {
				return nil, err // refused (incompatible, ...) before anything was created
			}
			np, err := e.CreateEmptyProfile(fam, name, "")
			if err != nil {
				return nil, err
			}
			out.NewProfile = &NewProfileOut{Path: np.Path, Name: np.Name, Family: np.Family}
			t = settingscopy.Profile{Path: np.Path, Family: fam}
		}
		targets = append(targets, t)
	}
	for _, sel := range rq.To {
		tp, err := ResolveLocal(ps, sel)
		if err != nil {
			return nil, err
		}
		if !tp.Exists {
			return nil, errors.New("the folder of profile " + tp.Name + " does not exist")
		}
		targets = append(targets, settingscopy.Profile{Path: tp.Path, Family: tp.Family, Version: tp.LastVersion})
		if !rq.DryRun {
			_, unlock, lerr := e.lockPath(ctx, tp.Path)
			if lerr != nil {
				return nil, lerr
			}
			defer unlock()
		}
	}
	o := settingscopy.Options{Categories: cats, DryRun: rq.DryRun}
	if !rq.DryRun {
		o.BackupDir = e.St.BackupDir()
	}
	res, err := settingscopy.Run(src, targets, o)
	if err != nil {
		return nil, err
	}
	out.Result = res
	if rq.DryRun && rq.New != "" {
		res.Targets[0].Path = "" // the profile does not exist yet
	}
	return out, nil
}
