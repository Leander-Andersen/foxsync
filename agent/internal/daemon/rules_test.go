package daemon

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/engine"
	"foxsync/internal/paths"
	"foxsync/internal/policy"
	"foxsync/internal/state"
)

// The background service uses newer rules at its next round, not when its engine is an hour old.
func TestTheServiceTakesOverNewerRules(t *testing.T) {
	dir := t.TempDir()
	st := &state.State{Env: paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	old := *policy.Embedded()
	old.Version--
	d := &Daemon{St: st, eng: &engine.Engine{St: st, Pol: &old}, engineAt: time.Now(), Opt: Options{Log: io.Discard}}
	if e := d.engine(context.Background()); e.Pol.Version != old.Version {
		t.Fatalf("version %d without newer rules on disk", e.Pol.Version)
	}
	if err := os.MkdirAll(st.Env.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, x := range []string{"", ".sig"} { // the released rules, as a command-line run stores them
		b, err := os.ReadFile("../../../policy/default.json" + x)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(st.PolicyCache()+x, b, 0o600)
	}
	if e := d.engine(context.Background()); e.Pol.Version != old.Version+1 {
		t.Fatalf("the service still uses version %d", e.Pol.Version)
	}
}
