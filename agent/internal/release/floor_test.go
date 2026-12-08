package release

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func withCompiledFloor(t *testing.T, v string) {
	t.Helper()
	old := compiledFloor
	compiledFloor = v
	t.Cleanup(func() { compiledFloor = old })
}

// A computer that updated from 0.10.9 never wrote a floor file. A hijacked server asks it to roll back to an old signed
// build: the floor compiled into the running build still refuses.
func TestCompiledFloorHoldsWhenTheFloorFileIsEmptyMissingOrCorrupt(t *testing.T) {
	withCompiledFloor(t, "0.10.9")
	for name, remembered := range map[string]string{"missing": "", "corrupt": "not a version\x00", "lower": "0.5.0"} {
		t.Run(name, func(t *testing.T) {
			s := &targetServer{version: "0.10.0", announce: "0.10.0", rollback: true}
			u, exe := newTargetUpdater(t, s, "0.11.0", &floorBox{})
			u.Floor = func() string { return remembered }
			u.RaiseFloor = nil
			if _, err := u.Fetch(context.Background()); !errors.Is(err, ErrBelowFloor) {
				t.Fatalf("Fetch must refuse a roll back below the compiled floor: %v", err)
			}
			var m Manifest
			m.Version, m.Files = "0.10.0", map[string]FileInfo{"foxsync-linux-amd64": {SHA256: "00", Size: 1}}
			if _, err := u.Apply(context.Background(), &m, true); !errors.Is(err, ErrBelowFloor) {
				t.Fatalf("Apply: %v", err)
			}
			if got, _ := os.ReadFile(exe); string(got) != string(elf("old")) || s.downloaded != 0 {
				t.Fatal("the binary changed or was downloaded")
			}
		})
	}
}

func TestCompiledFloorAllowsARollbackAtOrAboveIt(t *testing.T) {
	withCompiledFloor(t, "0.10.9")
	s := &targetServer{version: "0.10.9", announce: "0.10.9", rollback: true}
	u, _ := newTargetUpdater(t, s, "0.11.0", &floorBox{})
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := u.Assess(m); a.Action != ActRollback || a.Floor != "0.10.9" {
		t.Fatalf("%+v", a)
	}
}

func TestEffectiveFloorIsTheHigherOne(t *testing.T) {
	withCompiledFloor(t, "0.10.9")
	for _, c := range [][3]string{{"", "", "0.10.9"}, {"0.5.0", "", "0.10.9"}, {"0.11.1", "", "0.11.1"}, {"junk", "", "0.10.9"}} {
		if got := EffectiveFloor(c[0]); got != c[2] {
			t.Errorf("EffectiveFloor(%q) = %q; want %q", c[0], got, c[2])
		}
	}
	withCompiledFloor(t, "garbage") // a bad -X value counts as none
	if EffectiveFloor("") != "" || EffectiveFloor("0.2.0") != "0.2.0" {
		t.Fatal("a malformed compiled floor must be ignored")
	}
}

func TestLocalRollbackChecksThePreviousBinaryAgainstTheFloor(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "foxsync")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho foxsync 0.11.0 \\(commit x\\)\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := func(v string) {
		if err := os.WriteFile(exe+".prev", []byte("#!/bin/sh\necho foxsync "+v+" \\(commit x\\)\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	u := &Updater{Exe: exe, Current: "0.11.0", Floor: func() string { return "0.10.9" }}
	prev("0.10.0")
	if _, err := u.Rollback(); !errors.Is(err, ErrBelowFloor) {
		t.Fatalf("a previous binary below the floor must stay where it is: %v", err)
	}
	if _, err := os.Stat(exe + ".prev"); err != nil {
		t.Fatal("the kept binary must not be consumed")
	}
	prev("0.10.9")
	if _, err := u.Rollback(); err != nil {
		t.Fatalf("at the floor it is fine: %v", err)
	}
	// a previous binary that cannot tell its version cannot be checked: refused while a floor exists
	if err := os.WriteFile(exe+".prev", []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Rollback(); !errors.Is(err, ErrBelowFloor) {
		t.Fatalf("unknown version: %v", err)
	}
}
