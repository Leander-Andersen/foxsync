package setup

import "testing"

func TestStartMode(t *testing.T) {
	for _, c := range []struct {
		name                       string
		window, installed, starter bool
		want                       Mode
	}{
		{"foxsync-setup-a.example.org.exe", true, false, false, ShowWindow},
		{"FoxSync-Setup.exe", true, false, false, ShowWindow},
		{"renamed.exe", true, false, false, ShowWindow},
		{"foxsyncw.exe", true, true, false, OpenPage},
		{"foxsyncw.exe", true, false, true, ShowWindow},
		{"foxsync.exe", false, true, false, ShowHelp},
		{"foxsync-windows-amd64.exe", false, false, false, ShowHelp},
	} {
		if got := StartMode(c.name, c.window, c.installed, c.starter); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
