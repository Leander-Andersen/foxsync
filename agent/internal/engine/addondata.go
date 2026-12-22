package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// repairAddonData repairs add-on databases that do not fit their blob files (DESIGN section 70). The browser is closed.
// Moved files go into the local backup folder, below strays/; they are never uploaded.
func (e *Engine) repairAddonData(m state.Mapping) {
	probs := snapshot.InspectAddonData(m.Path)
	if len(probs) == 0 {
		return
	}
	name := m.LogicalID + "-" + unsafeName.ReplaceAllString(filepath.Base(m.Path), "_")
	save := filepath.Join(e.St.BackupDir(), "strays", name)
	var backups []string
	ents, _ := os.ReadDir(e.St.BackupDir())
	for _, de := range ents {
		if strings.HasPrefix(de.Name(), name+"-") && strings.HasSuffix(de.Name(), ".tar.gz") {
			backups = append(backups, filepath.Join(e.St.BackupDir(), de.Name()))
		}
	}
	slices.Reverse(backups) // newest first
	// Lost files stay lost: the backups are read again, and the owner told again, only when something changed.
	var seen []string
	if len(backups) > 0 {
		seen = append(seen, filepath.Base(backups[0]))
	}
	stray := false
	for _, p := range probs {
		seen = append(seen, p.DB+" "+strings.Join(p.Missing, ","))
		stray = stray || len(p.Stray) > 0
	}
	note, now := filepath.Join(save, "looked"), strings.Join(seen, "\n")
	if b, err := os.ReadFile(note); err == nil && string(b) == now && !stray {
		return
	}
	r := snapshot.RepairAddonData(m.Path, save, backups)
	for _, w := range r.Warnings {
		e.warnf("%s", w)
	}
	if r.Moved > 0 {
		e.warnf("repaired add-on data: moved %d file(s) that no database lists to %s, so the add-on can save again", r.Moved, r.SavedIn)
	}
	if r.Restored > 0 {
		e.warnf("repaired add-on data: put back %d missing file(s) from a backup on this computer", r.Restored)
	}
	if len(r.Lost) > 0 {
		e.warnf("%d add-on database(s) have lost a file that no backup is certain to hold; run foxsync doctor", len(r.Lost))
		if os.MkdirAll(save, 0o700) == nil {
			_ = os.WriteFile(note, []byte(now), 0o600)
		}
	}
}
