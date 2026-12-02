package localui

import "testing"

func TestNoBrowserOptOut(t *testing.T) {
	t.Setenv("DISPLAY", ":1")
	t.Setenv("FOXSYNC_NO_BROWSER", "1")
	if HasDisplay() || OpenBrowser("http://127.0.0.1:1/") {
		t.Fatal("FOXSYNC_NO_BROWSER must stop every browser launch")
	}
	t.Setenv("FOXSYNC_NO_BROWSER", "0")
	if NoBrowser() {
		t.Fatal("0 means off")
	}
}
