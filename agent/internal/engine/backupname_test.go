package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func backupNames(t *testing.T, e *Engine) (out []string) {
	t.Helper()
	es, err := os.ReadDir(e.St.BackupDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range es {
		out = append(out, x.Name())
	}
	return out // sorted by name
}

// Two applies of one round can fall in the same second: each keeps its own backup, and the later one sorts later.
func TestBackupsOfOneSecondKeepTheirOwnNames(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	var made []string
	for range 12 { // several in the same second, whenever that second starts
		p, err := r.b.backupProfile(r.mb, nil)
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, filepath.Base(p))
	}
	if got := backupNames(t, r.b); !slices.Equal(got, made) {
		t.Fatalf("made %v, sorted by name the folder has %v", made, got)
	}
}

// The browser writes while the backup is made: the apply is refused and removes its own backup. The older ones all stay,
// also when there are as many as are kept.
func TestRefusedApplyKeepsEveryOlderBackup(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	syncBoth(t, r)
	joined(t, r)
	if err := os.RemoveAll(r.b.St.BackupDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.b.St.BackupDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	var old []string
	for i := range keptBackups {
		at := time.Date(2020, 1, 1, 0, 0, i, 0, time.UTC).Format("20060102T150405Z")
		old = append(old, fmt.Sprintf("%s-%s-%s.tar.gz", r.mb.LogicalID, filepath.Base(r.mb.Path), at))
		if err := os.WriteFile(filepath.Join(r.b.St.BackupDir(), old[i]), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	res, err := r.b.PushProfile(r.ctx, r.mb)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.b.RestoreProfile(r.ctx, r.mb, RestoreOpts{seen: r.b.seenAfter(res), backedUp: func() { putFile(t, r.mb, "native-a.dat", "typed on B") }})
	var ch *ErrChanged
	if !errors.As(err, &ch) {
		t.Fatal("want the apply refused, got", err)
	}
	if got := backupNames(t, r.b); !slices.Equal(got, old) {
		t.Fatalf("the older backups are not all there:\n%v", got)
	}
}
