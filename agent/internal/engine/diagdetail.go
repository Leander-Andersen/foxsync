package engine

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"foxsync/internal/diag"
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// The detailed level of the diagnostics (DESIGN section 101): what every step found, left out, uploaded and wrote.
// Counts and listed values only; nothing here does anything unless ctx carries a run.

// diagBegin starts the run of one push, pull, apply or first transfer of a profile.
func (e *Engine) diagBegin(ctx context.Context, m state.Mapping) context.Context {
	family := diag.FamilyFirefox
	if isChromium(m) {
		family = diag.FamilyChromium
	}
	return diag.For(e.St).Begin(ctx, diag.ParseBrowser(m.Family), family)
}

// diagScan records what reading a profile found and what it left out, by reason.
func (e *Engine) diagScan(ctx context.Context, m state.Mapping, st *snapshot.Staged, took time.Duration) {
	run := diag.RunOf(ctx)
	if run == nil {
		return
	}
	s := diag.Stage{Step: diag.DetailScan, DurationMS: diag.Millis(took), ReadMS: diag.Millis(took)}
	history, chromium := "places.sqlite", isChromium(m)
	if chromium {
		history = "History"
	}
	for rel, f := range st.Files {
		s.Found.Files++
		if rel == history && f.StagePath != "" {
			s.Found.History = places.HistoryRows(f.StagePath, chromium)
		}
	}
	staged := len(st.Files)
	for _, x := range st.Exts {
		s.Found.Extensions++
		staged += len(x.Storage)
		if x.XPI != nil {
			staged++
		}
	}
	if st.Bookmarks != nil {
		n, _ := st.Bookmarks.Counts()
		s.Found.Bookmarks = uint64(n)
	}
	for _, p := range st.Prefs {
		s.Found.Settings += uint64(len(p))
	}
	for _, d := range st.Deferred {
		switch {
		case d.TooLarge:
			s.Why.TooLarge++
		case d.Reason == "":
			s.Why.InUse++
		default:
			s.Why.Unreadable++
		}
		s.LeftOut.Files++
	}
	// what the rules leave out: every other file of the profile folder
	total := 0
	_ = filepath.WalkDir(m.Path+string(filepath.Separator), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			total++
		}
		return nil
	})
	own := 1 // prefs.js
	if chromium {
		own = 2 // Preferences and Bookmarks
		// extensions of a Chromium browser are not synced: that they are there is what explains an empty result
		if list, err := os.ReadDir(filepath.Join(m.Path, "Extensions")); err == nil {
			for _, x := range list {
				if x.IsDir() && x.Name() != "Temp" {
					s.LeftOut.Extensions++
				}
			}
		}
	}
	excluded := max(total-staged-len(st.Deferred)-own, 0)
	s.LeftOut.Files += uint64(excluded)
	s.LeftOut.Settings = uint64(st.LeftPrefs)
	s.Why.Excluded = uint64(excluded) + uint64(st.LeftPrefs) + s.LeftOut.Extensions
	run.Step(s)
}

// diagCounts is what one layer's manifest holds. history is what the scan found in the history database.
func diagCounts(man *snapshot.Manifest, history uint64) diag.Counts {
	c := diag.Counts{Settings: uint64(len(man.Prefs)), Extensions: uint64(len(man.Extensions)), Files: uint64(len(man.Files))}
	if man.Bookmarks != nil {
		n, _ := man.Bookmarks.Counts()
		c.Bookmarks = uint64(n)
	}
	for _, rel := range []string{"places.sqlite", "History"} {
		if _, ok := man.Files[rel]; ok {
			c.History = history
		}
	}
	return c
}

func diagHistory(m state.Mapping, st *snapshot.Staged) uint64 {
	rel, chromium := "places.sqlite", isChromium(m)
	if chromium {
		rel = "History"
	}
	if f := st.Files[rel]; f != nil && f.StagePath != "" {
		return places.HistoryRows(f.StagePath, chromium)
	}
	return 0
}

// diagUpload records how one layer of a push ended.
func diagUpload(ctx context.Context, start time.Time, layer string, r LayerResult, err error) {
	run := diag.RunOf(ctx)
	if run == nil {
		return
	}
	s := diag.Stage{Step: diag.DetailUpload, Layer: diag.ParseLayer(layer), DurationMS: diag.Millis(time.Since(start)), ReadMS: diag.Millis(r.read)}
	switch {
	case err != nil:
		s.Result, s.Code = diag.ResultFailed, diagCode(err)
	case r.Status == StPushed || r.Status == StMerged:
		s.Uploaded = r.counts
	case r.Status == StConflict:
		s.Result, s.Code = diag.ResultFailed, diag.CodeConflict
	default:
		s.Result = diag.ResultNothing
	}
	run.Step(s)
}

// diagWritten records what an apply wrote into the browser.
func diagWritten(ctx context.Context, start time.Time, apply time.Duration, layers map[string]*snapshot.Manifest, res *snapshot.ApplyResult) {
	run := diag.RunOf(ctx)
	if run == nil {
		return
	}
	s := diag.Stage{Step: diag.DetailApply, DurationMS: diag.Millis(time.Since(start)), ApplyMS: diag.Millis(apply)}
	for _, man := range layers {
		if man == nil {
			continue
		}
		c := diagCounts(man, 0)
		s.Found.Settings += c.Settings
		s.Found.Bookmarks += c.Bookmarks
		s.Found.Extensions += c.Extensions
		s.Found.Files += c.Files
	}
	s.Written = s.Found
	s.Written.Files = uint64(res.Written)
	if res.BookmarksPending {
		s.Written.Bookmarks = 0
		s.LeftOut.Bookmarks = s.Found.Bookmarks
	}
	s.LeftOut.Files = uint64(len(res.Kept) + len(res.Unreceived))
	s.Why.Unreadable = uint64(len(res.Kept))
	s.Why.Excluded = uint64(len(res.Unreceived))
	if res.Written+res.Deleted == 0 {
		s.Result = diag.ResultNothing
	}
	run.Step(s)
}

// diagSummary records the end of a push, pull, apply or first transfer. A quiet round (no step, no error) is not one.
func diagSummary(ctx context.Context, step diag.Step, start time.Time, err error) {
	run := diag.RunOf(ctx)
	detail := map[diag.Step]diag.DetailStep{diag.StepPush: diag.DetailPush, diag.StepPull: diag.DetailPull, diag.StepFirstTransfer: diag.DetailFirstTransfer}
	d, ok := detail[step]
	if run == nil || !ok || err == nil && run.Steps() == 0 {
		return
	}
	s := diag.Stage{Step: d, DurationMS: diag.Millis(time.Since(start))}
	if err != nil {
		s.Result, s.Code = diag.ResultFailed, diagCode(err)
	}
	run.Summary(s)
}
