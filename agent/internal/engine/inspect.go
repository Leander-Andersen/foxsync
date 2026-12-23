package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// ExtSize is what one extension weighs in a layer manifest (PF-3): its XPI and its storage files.
type ExtSize struct {
	ID           string
	Name         string // the add-on's own name when its extensions.json entry has one, else the id
	XPI          int64
	Storage      int64
	StorageFiles int
}

func (x ExtSize) Total() int64 { return x.XPI + x.Storage }

func humanBytes(n int64) string {
	const k = 1024
	switch {
	case n >= k*k*k:
		return fmt.Sprintf("%.1f GiB", float64(n)/(k*k*k))
	case n >= k*k:
		return fmt.Sprintf("%.1f MiB", float64(n)/(k*k))
	case n >= k:
		return fmt.Sprintf("%.1f KiB", float64(n)/k)
	}
	return fmt.Sprintf("%d B", n)
}

// extName is the display name of an extension record (defaultLocale.name), "" when unknown.
func extName(r *snapshot.ExtRecord) string {
	var dl struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(r.Entry["defaultLocale"], &dl) == nil {
		return dl.Name
	}
	return ""
}

func extSize(id string, r *snapshot.ExtRecord) ExtSize {
	x := ExtSize{ID: id, Name: extName(r)}
	if x.Name == "" {
		x.Name = id
	}
	if r.XPI != nil {
		x.XPI = r.XPI.Size
	}
	for _, f := range r.Storage {
		x.Storage += f.Size
		x.StorageFiles++
	}
	return x
}

// ExtSizes lists the extensions of a manifest, heaviest first.
func ExtSizes(man *snapshot.Manifest) []ExtSize {
	out := make([]ExtSize, 0, len(man.Extensions))
	for id, r := range man.Extensions {
		out = append(out, extSize(id, r))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total() != out[j].Total() {
			return out[i].Total() > out[j].Total()
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Inspect prints the structure of the layer manifests (file paths, sizes, pref names, bookmark
// counts). It never prints pref values or file contents (conflict entries show kind, key and which side was kept).
func (e *Engine) Inspect(ctx context.Context, ms []state.Mapping, snapshot string) error {
	if len(ms) == 0 {
		return errors.New("no linked profile")
	}
	m := ms[0]
	e, kerr := e.scoped(ctx, m.LogicalID)
	if kerr != nil {
		return kerr
	}
	// every layer of the copies linked here (a synced profile linked in both browsers: common, firefox, waterfox)
	var layers []layerSpec
	seen := map[string]bool{}
	for _, x := range ms {
		for _, l := range layersOf(x) {
			if !seen[l.Name] {
				seen[l.Name] = true
				layers = append(layers, l)
			}
		}
	}
	for _, l := range layers {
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
			e.printf("  file  %-45s %9d B  mode %04o  %d chunk(s)  content %.12s\n", p, f.Size, f.Mode, len(f.Chunks), fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(f.Chunks, " ")))))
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
		var xpiTotal, storTotal int64
		sizes := ExtSizes(man)
		for _, x := range sizes {
			xpiTotal += x.XPI
			storTotal += x.Storage
		}
		if len(sizes) > 0 {
			e.printf("  extensions: %d, XPI %s + storage %s = %s (heaviest first)\n", len(sizes), humanBytes(xpiTotal), humanBytes(storTotal), humanBytes(xpiTotal+storTotal))
		}
		for _, x := range sizes {
			e.printf("  ext   %-40s %-28.28s XPI %9s  storage %9s in %d file(s)\n", x.ID, x.Name, humanBytes(x.XPI), humanBytes(x.Storage), x.StorageFiles)
		}
		if l.Name == "common" {
			e.printExcludedExt(m.Path, sizes)
		}
		if lv := lookView(man.Look, man); lv != nil {
			icon := lv.Avatar
			if icon == "" {
				icon = "custom image"
			}
			e.printf("  look      icon %s, picker colours %s / %s, theme %s (%s), from %s\n", icon, orNone(lv.ThemeBg), orNone(lv.ThemeFg), lv.ThemeName, lv.ThemeID, orNone(lv.From))
		}
		for _, c := range man.Conflicts {
			if c.Decided() {
				continue
			}
			e.printf("  conflict  %-12s %-40s kept=%s at=%d\n", c.Kind, c.Key, c.Kept, c.At)
		}
	}
	return nil
}

// printExcludedExt lists, from this device's profile folder, extension storage that the policy leaves
// out of snapshots (PF-3) so the saving is visible. The numbers are local: excluded files are never in a
// manifest.
func (e *Engine) printExcludedExt(profileDir string, sizes []ExtSize) {
	ex := snapshot.ExcludedExtStorage(profileDir, e.Pol)
	if len(ex) == 0 {
		return
	}
	names := map[string]string{}
	for _, x := range sizes {
		names[x.ID] = x.Name
	}
	var total int64
	for _, x := range ex {
		if !x.PasswordManager {
			total += x.Bytes
		}
	}
	if total > 0 {
		e.printf("  skipped (cache): %s on this device, not synced (the extension rebuilds it)\n", humanBytes(total))
	}
	for _, x := range ex {
		name := names[x.ID]
		if name == "" {
			name = x.ID
		}
		if x.PasswordManager {
			e.printf("  ext   %-40s %-28.28s skipped (password manager data) %9s in %d file(s)\n", x.ID, name, humanBytes(x.Bytes), x.Files)
			continue
		}
		e.printf("  ext   %-40s %-28.28s skipped (cache) %9s in %d file(s): %s\n", x.ID, name, humanBytes(x.Bytes), x.Files, strings.Join(x.Databases, ", "))
	}
}
