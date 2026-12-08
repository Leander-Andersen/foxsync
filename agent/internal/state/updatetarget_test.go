package state

import (
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/paths"
)

func TestUpdateFloorOnlyRises(t *testing.T) {
	d := t.TempDir()
	st := &State{Env: paths.Env{Home: d, ConfigDir: filepath.Join(d, "cfg"), DataDir: filepath.Join(d, "data")}}
	if st.UpdateFloor() != "" {
		t.Fatal("a new computer has no floor")
	}
	st.RaiseUpdateFloor("0.10.9")
	st.RaiseUpdateFloor("0.9.0") // lower: ignored
	st.RaiseUpdateFloor("garbage")
	st.RaiseUpdateFloor("")
	if got := st.UpdateFloor(); got != "0.10.9" {
		t.Fatalf("floor %q", got)
	}
	st.RaiseUpdateFloor("0.11.0-b.1")
	if got := st.UpdateFloor(); got != "0.11.0-b.1" {
		t.Fatalf("floor %q", got)
	}
	st.RaiseUpdateFloor("0.11.0") // a plain release is above its own builds
	if got := st.UpdateFloor(); got != "0.11.0" {
		t.Fatalf("floor %q", got)
	}
}

func TestTargetNoteRoundTrip(t *testing.T) {
	d := t.TempDir()
	st := &State{Env: paths.Env{Home: d, ConfigDir: filepath.Join(d, "cfg"), DataDir: filepath.Join(d, "data")}}
	if st.LoadTargetNote() != nil {
		t.Fatal("none yet")
	}
	if err := st.SaveTargetNote(TargetNote{Target: "0.11.0", Action: "up_to_date", CheckedAt: 5}); err != nil {
		t.Fatal(err)
	}
	if n := st.LoadTargetNote(); n == nil || n.Target != "0.11.0" || n.Action != "up_to_date" {
		t.Fatalf("%+v", n)
	}
}

// Another foxsync process (daemon, CLI, GUI) may be raising the floor too: the raise waits for the file lock, so a
// read-compare-write of one process can never overwrite the other's higher value.
func TestRaiseUpdateFloorWaitsForTheFileLock(t *testing.T) {
	d := t.TempDir()
	st := &State{Env: paths.Env{Home: d, ConfigDir: filepath.Join(d, "cfg"), DataDir: filepath.Join(d, "data")}}
	other := &State{Env: st.Env} // a second handle, as a second process would have
	unlock, err := other.flock(floorLockFile, true)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { st.RaiseUpdateFloor("0.10.9"); close(done) }()
	select {
	case <-done:
		t.Fatal("the floor was written while another process held the lock")
	case <-time.After(300 * time.Millisecond):
	}
	if st.UpdateFloor() != "" {
		t.Fatal("written under the lock")
	}
	unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the raise never finished")
	}
	if st.UpdateFloor() != "0.10.9" {
		t.Fatalf("floor %q", st.UpdateFloor())
	}
}
