package localui

import (
	"testing"

	"foxsync/internal/discover"
)

func TestEveryBrowsersLayerIsValid(t *testing.T) {
	for _, l := range append([]string{"common", discover.Firefox, discover.Waterfox}, discover.ChromiumBrowsers...) {
		if !validLayer(l) {
			t.Errorf("%s is refused", l)
		}
	}
	if validLayer("") || validLayer("other") {
		t.Error("an unknown layer is accepted")
	}
	id := "x"
	if hasHead(map[string]*string{"common": nil}) || !hasHead(map[string]*string{"common": nil, "chromium": &id}) {
		t.Error("hasHead")
	}
}
