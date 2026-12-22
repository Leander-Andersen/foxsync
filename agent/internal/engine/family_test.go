package engine

import (
	"strings"
	"testing"

	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

func TestManifestFamilyMustMatchTheMapping(t *testing.T) {
	t.Parallel()
	gecko := &snapshot.Manifest{V: 2, Layer: "common"}
	chrome := &snapshot.Manifest{V: 3, Fam: snapshot.FamChromium, Layer: "common"}
	cases := []struct {
		browser string
		man     *snapshot.Manifest
		ok      bool
	}{
		{"firefox", gecko, true}, {"waterfox", gecko, true}, {"chromium", chrome, true}, {"brave", chrome, true},
		{"firefox", chrome, false}, {"waterfox", chrome, false}, {"chromium", gecko, false}, {"edge", gecko, false},
	}
	for _, c := range cases {
		err := checkManifestFamily(state.Mapping{Path: "/x/Default", Family: c.browser}, c.man, "common")
		if (err == nil) != c.ok {
			t.Errorf("%s with fam %q: err=%v, want ok=%v", c.browser, c.man.Fam, err, c.ok)
		}
		if err != nil && !strings.Contains(err.Error(), "nothing was changed") {
			t.Errorf("message: %v", err)
		}
	}
	if err := checkManifestFamily(state.Mapping{Family: "firefox"}, nil, "common"); err != nil {
		t.Error("an absent layer is not a mismatch")
	}
}
