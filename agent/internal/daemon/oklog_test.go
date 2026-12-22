package daemon

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"foxsync/internal/state"
)

// foxsync doctor counts a failure as got over only after a later line about the same profile, so a good round must
// leave one even when nothing was uploaded: after a failure, and the first time after the start.
func TestAGoodRoundAfterAFailureOrAStartIsLogged(t *testing.T) {
	var out bytes.Buffer
	d := &Daemon{Opt: Options{Log: &out}}
	m := state.Mapping{LogicalID: "01M00000000000000000000001", Family: "waterfox"}
	w := &watch{}
	d.ok(w, m, "push")
	if !strings.Contains(out.String(), `msg="first round since the start went through" profile="01M00000000000000000000001" family="waterfox" round="push"`) {
		t.Fatalf("%q", out.String())
	}
	out.Reset()
	d.ok(w, m, "push")
	if out.Len() != 0 {
		t.Fatalf("an ordinary round says nothing: %q", out.String())
	}
	w.backoff = time.Minute
	d.ok(w, m, "push")
	if !strings.Contains(out.String(), "syncing again after a problem") || w.backoff != 0 {
		t.Fatalf("%q", out.String())
	}
}
