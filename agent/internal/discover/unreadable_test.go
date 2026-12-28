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

func TestNotOnWindowsIsOneLine(t *testing.T) {
	d := t.TempDir()
	mk := func(family, name string) Root {
		p := filepath.Join(d, name)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return Root{Family: family, Path: p}
	}
	roots := []Root{mk(Chrome, "c"), mk(Brave, "b"), {Family: Edge, Path: filepath.Join(d, "none")}, mk(OperaGX, "g")}
	got := notOnWindows(roots)
	if len(got) != 1 || got[0].Browser != "" || got[0].Why != "Not synced on Windows yet: Chrome, Brave and Opera GX." {
		t.Errorf("%+v", got)
	}
	if got := notOnWindows(roots[:1]); got[0].Why != "Not synced on Windows yet: Chrome." {
		t.Errorf("%+v", got)
	}
	if got := notOnWindows(nil); got != nil {
		t.Errorf("%+v", got)
	}
}
