package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/state"
)

func TestTrashRetentionIsOffByDefaultAndRunsDaily(t *testing.T) {
	d, _, log, _ := updDaemon(t, true)
	trash := d.St.TrashDir()
	old := filepath.Join(trash, time.Now().Add(-400*24*time.Hour).Format("20060102-150405")+"-firefox-abc.default")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	exists := func() bool { _, err := os.Lstat(old); return err == nil }

	d.maybeTrashPurge() // setting off: nothing is ever deleted
	if !exists() || strings.Contains(log.String(), "trash") {
		t.Fatalf("removed with the retention off: %s", log)
	}

	if err := d.St.SetTrashDays(30); err != nil {
		t.Fatal(err)
	}
	d.trashAt = time.Time{}
	d.maybeTrashPurge()
	if exists() || !strings.Contains(log.String(), "trash: removed an entry") {
		t.Fatalf("not removed with 30 days on: %s", log)
	}

	// once a day: a second old entry survives a second look within 24 h
	old2 := filepath.Join(trash, time.Now().Add(-400*24*time.Hour).Format("20060102-150405")+"-firefox-def.work")
	if err := os.MkdirAll(old2, 0o700); err != nil {
		t.Fatal(err)
	}
	d.trashAt = time.Time{}
	d.maybeTrashPurge()
	if _, err := os.Lstat(old2); err != nil {
		t.Fatal("cleaned twice within a day")
	}
	_ = os.WriteFile(d.St.TrashPurgeStamp(), []byte("1\n"), 0o600) // long ago
	d.trashAt = time.Time{}
	d.maybeTrashPurge()
	if _, err := os.Lstat(old2); err == nil {
		t.Fatal("not cleaned after the day passed")
	}
}

func TestTrashDaysSetting(t *testing.T) {
	d, _, _, _ := updDaemon(t, true)
	if d.St.TrashDays() != 0 {
		t.Fatal("default must be off")
	}
	if err := d.St.SetTrashDays(14); err != nil || d.St.TrashDays() != 14 {
		t.Fatalf("set 14: %v %d", err, d.St.TrashDays())
	}
	if err := d.St.SetTrashDays(99999); err == nil {
		t.Fatal("absurd retention accepted")
	}
	if err := d.St.SetTrashDays(0); err != nil || d.St.TrashDays() != 0 {
		t.Fatalf("off: %v %d", err, d.St.TrashDays())
	}
}

func TestWaitingDevicesNote(t *testing.T) {
	d, _, _, _ := updDaemon(t, true)
	now := time.Now()
	if len(d.St.WaitingDevices(now, time.Minute)) != 0 {
		t.Fatal("empty at start")
	}
	if err := d.St.SaveWaitingDevices([]state.WaitingDevice{{ID: "01HX", Name: "laptop"}}, now); err != nil {
		t.Fatal(err)
	}
	if got := d.St.WaitingDevices(now, time.Minute); len(got) != 1 || got[0].Name != "laptop" {
		t.Fatalf("got %v", got)
	}
	if len(d.St.WaitingDevices(now.Add(time.Hour), 10*time.Minute)) != 0 {
		t.Fatal("a stale note must count as none")
	}
	_ = d.St.SaveWaitingDevices(nil, now)
	if len(d.St.WaitingDevices(now, time.Minute)) != 0 {
		t.Fatal("not cleared")
	}
}
