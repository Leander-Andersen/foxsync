package snapshot

import (
	"testing"

	"foxsync/internal/places"
)

// Permissions that stay on this computer are compared by origin, so their numbers are translated with the file's.
func TestTranslateNumbersTimedPermissions(t *testing.T) {
	f := &StagedFile{Timed: []places.PermKey{{Origin: "https://a.example^userContextId=6", Type: "geo"}}}
	s := &Staged{Files: map[string]*StagedFile{"permissions.sqlite": f}}
	s.TranslateNumbers(func(int64) int64 { return 8 })
	if got := f.Timed[0].Origin; got != "https://a.example^userContextId=8" {
		t.Error(got)
	}
}
