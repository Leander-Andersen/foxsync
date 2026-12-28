package discover

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOperaAndSnapProfiles(t *testing.T) {
	home := t.TempDir()
	mk := func(p string) {
		t.Helper()
		full := filepath.Join(home, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mk(".config/opera/Local State")
	mk(".config/opera/Default/Preferences")
	mk("snap/opera-gx/current/.config/opera-gx/Default/Preferences")
	mk("snap/brave/current/.config/BraveSoftware/Brave-Browser/Default/Preferences")
	mk("snap/vivaldi/current/.config/vivaldi/Default/Preferences")
	mk(".var/app/com.opera.Opera/config/opera/Preferences") // the profile in the data folder itself: not readable
	got := map[string]int{}
	ps, err := Discover(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		got[p.Family]++
	}
	for _, b := range []string{Opera, OperaGX, Brave, Vivaldi} {
		if got[b] != 1 {
			t.Errorf("%s profiles: %d", b, got[b])
		}
	}
	u := UnreadableBrowsers(home, nil)
	if len(u) == 0 {
		t.Fatal("nothing reported")
	}
	for _, x := range u {
		if x.Browser != Opera {
			t.Errorf("reported though readable: %+v", x)
		}
	}
}
