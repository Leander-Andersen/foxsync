package fsutil

import "testing"

func TestWindowsUnsafeName(t *testing.T) {
	bad := []string{"a:b", "a.txt:stream", "CON", "nul.txt", "Com1", "lpt9.log", "name.", "name ", "a?b", "a|b", "x\x01y", "AUX.tar.gz", "COM¹", "lpt².txt", "COM³"}
	for _, n := range bad {
		if !WindowsUnsafeName(n) {
			t.Errorf("%q should be unsafe on Windows", n)
		}
	}
	good := []string{"prefs.js", "places.sqlite", "extensions", "COM10", "console", "a b", "x-y_z.json", "lpt0"}
	for _, n := range good {
		if WindowsUnsafeName(n) {
			t.Errorf("%q should be fine on Windows", n)
		}
	}
}
