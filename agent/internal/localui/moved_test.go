package localui

import "testing"

func TestInstallerMoved(t *testing.T) {
	for img, want := range map[string]bool{
		`C:\Config.Msi\4cead4e.rbf`:                     true,
		`d:\config.msi\1.RBF`:                           true,
		`C:\Users\Alice\AppData\Local\Config.Msi\a.rbf`: false,
		`C:\Users\Alice\Config.Msi\a.rbf`:               false,
		`C:\Config.Msi\sub\a.rbf`:                       false,
		`C:\Config.Msi\a.exe`:                           false,
		`\\server\Config.Msi\a.rbf`:                     false,
		``:                                              false,
	} {
		if installerMoved(img) != want {
			t.Errorf("%q: want %v", img, want)
		}
	}
}
