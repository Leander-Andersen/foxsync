package engine

import (
	"context"
	"sort"

	"foxsync/internal/state"
)

// Inspect prints the structure of the layer manifests (file paths, sizes, pref names, bookmark
// counts). It never prints pref values or file contents (conflict entries show kind, key and which side was kept).
func (e *Engine) Inspect(ctx context.Context, m state.Mapping, snapshot string) error {
	e, kerr := e.scoped(ctx, m.LogicalID)
	if kerr != nil {
		return kerr
	}
	for _, l := range layersOf(m) {
		sid := ""
		if snapshot != "" {
			s, err := e.API.GetSnapshot(ctx, snapshot)
			if err != nil {
				return err
			}
			if s.Layer != l.Name {
				continue
			}
			sid = s.ID
		} else {
			var err error
			if sid, err = e.API.Head(ctx, m.LogicalID, l.Name); err != nil {
				return err
			}
		}
		if sid == "" {
			e.printf("layer %s: no snapshot\n", l.Name)
			continue
		}
		load := e.LoadManifest
		if snapshot == "" {
			load = e.LoadHeadManifest
		}
		_, _, man, err := load(ctx, m.LogicalID, l.Name, sid)
		if err != nil {
			return err
		}
		e.printf("layer %s snapshot %s: %d files, %d prefs, %d bytes\n", l.Name, sid, len(man.Files), len(man.Prefs), man.Size())
		var paths []string
		for p := range man.Files {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			f := man.Files[p]
			e.printf("  file  %-45s %9d B  mode %04o  %d chunk(s)\n", p, f.Size, f.Mode, len(f.Chunks))
		}
		var names []string
		for n := range man.Prefs {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			e.printf("  pref  %s\n", n)
		}
		if man.Bookmarks != nil {
			b, f := man.Bookmarks.Counts()
			e.printf("  bookmarks: %d bookmarks, %d folders, %d tombstones\n", b, f, len(man.Bookmarks.Tombstones))
		}
		var exts []string
		for id := range man.Extensions {
			exts = append(exts, id)
		}
		sort.Strings(exts)
		for _, id := range exts {
			r := man.Extensions[id]
			e.printf("  ext   %-40s %d storage file(s)\n", id, len(r.Storage))
		}
		for _, c := range man.Conflicts {
			e.printf("  conflict  %-12s %-40s kept=%s at=%d\n", c.Kind, c.Key, c.Kept, c.At)
		}
	}
	return nil
}
