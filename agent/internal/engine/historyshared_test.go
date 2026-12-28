package engine

import (
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/chromium"
	"foxsync/internal/snapshot"
)

// mkVisits writes a History database with one visit per time.
func mkVisits(t *testing.T, path string, times ...int64) {
	t.Helper()
	_ = os.Remove(path)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, _ := db.Begin()
	for _, q := range []string{`CREATE TABLE urls(id INTEGER PRIMARY KEY, url LONGVARCHAR)`, `CREATE TABLE visits(id INTEGER PRIMARY KEY, url INTEGER, visit_time INTEGER)`} {
		if _, err := tx.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for i, at := range times {
		if _, err := tx.Exec(`INSERT INTO urls VALUES (?, 'https://example.org/' || ?)`, i+1, at); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO visits VALUES (?,?,?)`, i+1, i+1, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func ago(days int) int64 { return chromium.ChromeTime(time.Now().Unix() - int64(days)*86400) }

// A visit that is gone is marked unless the browser may simply have forgotten it; the mark goes into the shared layer,
// stays there although an older foxsync drops it, and the choice travels with it.
func TestDeletedVisitsAreMarkedAndShared(t *testing.T) {
	a, am := storeComputer(t, "chromium")
	history := filepath.Join(am.Path, "History")
	recent, kept, old := ago(2), ago(3), ago(85)
	mkVisits(t, history, recent, kept, old)
	if err := a.noteVisits(am, history); err != nil {
		t.Fatal(err)
	}
	mkVisits(t, history, kept)
	if err := a.noteVisits(am, history); err != nil {
		t.Fatal(err)
	}
	if err := a.SetOtherHistory(am, true); err != nil {
		t.Fatal(err)
	}
	send := func(base *snapshot.Manifest) (*snapshot.Manifest, *snapshot.Staged) {
		st, man := &snapshot.Staged{}, &snapshot.Manifest{}
		a.historySet(am, st, man, base)
		return man, st
	}
	man, st := send(nil)
	got := snapshot.ReadHistoryShared(man.Prefs)
	if got.Choice != "on" || len(got.Gone) != 1 {
		t.Fatalf("%+v", got)
	}
	a.commitHistory(am, st)
	// an older foxsync sent the layer without any of it
	man, _ = send(&snapshot.Manifest{})
	if back := snapshot.ReadHistoryShared(man.Prefs); back.Choice != "on" || !maps.Equal(back.Gone, got.Gone) {
		t.Fatalf("%+v", back)
	}
	// another computer's choice and marks arrive
	b, bm := storeComputer(t, "brave")
	other := &snapshot.Manifest{}
	snapshot.SetHistoryShared(other, snapshot.HistoryShared{Choice: "off", Gone: got.Gone})
	b.noteHistory(bm, other)
	if s := b.OtherHistoryOf(bm); s.On {
		t.Fatal("on although switched off elsewhere")
	}
	st, man = &snapshot.Staged{}, &snapshot.Manifest{}
	b.historySet(bm, st, man, nil)
	if !maps.Equal(snapshot.ReadHistoryShared(man.Prefs).Gone, got.Gone) {
		t.Fatal("marks not kept")
	}
}

// Over the bound the oldest days go, and nothing that old is added any more.
func TestMarksAreBounded(t *testing.T) {
	defer func(n int) { maxMarks = n }(maxMarks)
	maxMarks = 3
	today := chromeDay(ago(0))
	h := snapshot.HistoryShared{Gone: map[uint64]int64{1: today - 30, 2: today - 20, 3: today - 20, 4: today - 10, 5: today, 6: today - 200}}
	boundMarks(&h, time.Now())
	if len(h.Gone) > 3 || h.Floor != today-19 || h.Gone[4] == 0 || h.Gone[5] == 0 {
		t.Fatalf("%+v", h)
	}
}

// The copy kept before history is added has its own place: it never counts against the full backups.
func TestHistoryCopyLeavesFullBackups(t *testing.T) {
	e, m := storeComputer(t, "chromium")
	history := filepath.Join(m.Path, "History")
	writeFile(t, history, "x")
	for i := range keptBackups {
		writeFile(t, filepath.Join(e.St.BackupDir(), m.LogicalID+"-Default-2026010"+string(rune('0'+i%10))+"T0000"+string(rune('a'+i/10))+".tar.gz"), "full")
	}
	for range 30 {
		if err := e.keepHistoryCopy(m, history); err != nil {
			t.Fatal(err)
		}
	}
	e.rotateBackups(m.LogicalID, keptBackups)
	ents, _ := os.ReadDir(e.St.BackupDir())
	if len(ents) != keptBackups+1 {
		t.Fatalf("%d files, want %d", len(ents), keptBackups+1)
	}
}
