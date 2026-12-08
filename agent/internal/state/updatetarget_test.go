package state

import (
	"path/filepath"
	"testing"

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
