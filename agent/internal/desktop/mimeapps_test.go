package desktop

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"foxsync/internal/paths"
)

func homeEnv(t *testing.T) paths.Env {
	if runtime.GOOS == "windows" {
		t.Skip("mimeapps.list is the desktop's of other systems")
	}
	h := t.TempDir()
	return paths.Env{Home: h, DataDir: filepath.Join(h, "share", "foxsync"), XDGConfig: filepath.Join(h, "config")}
}

func TestMimeappsLinkAndModeAreKept(t *testing.T) {
	env := homeEnv(t)
	os.MkdirAll(env.XDGConfig, 0o700)
	real := filepath.Join(env.Home, "dotfiles-mimeapps")
	os.WriteFile(real, []byte("[Default Applications]\ntext/html=f.desktop\n"), 0o600)
	l := filepath.Join(env.XDGConfig, "mimeapps.list")
	os.Symlink(real, l)
	if _, err := Install(env, "/opt/foxsync", false); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(l); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the person's link to their own file was replaced by a file")
	}
	if fi, _ := os.Stat(real); fi.Mode().Perm() != 0o600 {
		t.Error("mode", fi.Mode())
	}
}

func TestUnusableMimeappsStopsNothingElse(t *testing.T) {
	env := homeEnv(t)
	Install(env, "/opt/foxsync", false)
	l := filepath.Join(env.XDGConfig, "mimeapps.list")
	os.Remove(l)
	os.MkdirAll(l, 0o700) // cannot be read as a file
	if _, err := Remove(env, false); err != nil {
		t.Error(err)
	}
	if _, e := os.Lstat(appEntryPath(env)); e == nil {
		t.Error("uninstall left the menu entry")
	}
	env = homeEnv(t)
	os.MkdirAll(filepath.Join(env.XDGConfig, "mimeapps.list"), 0o700)
	if _, err := Install(env, "/opt/foxsync", false); err != nil {
		t.Error(err)
	}
	if _, e := os.Lstat(appEntryPath(env)); e != nil {
		t.Error("install made no menu entry")
	}
}

func TestSpacesInMimeapps(t *testing.T) {
	for _, l := range []string{"[Default Applications]\nx-scheme-handler/foxsync = other.desktop\n",
		"[Default Applications]\r\nx-scheme-handler/foxsync=other.desktop\r\n"} {
		if got := withLinkDefault(l, true); got != l {
			t.Errorf("%q", got)
		}
	}
	if got := withLinkDefault("[Default Applications]\nx-scheme-handler/foxsync = foxsync-link.desktop;\n", false); got != "[Default Applications]\n" {
		t.Errorf("%q", got)
	}
}

func TestProgramGone(t *testing.T) {
	there := filepath.Join(t.TempDir(), "foxsyncw.exe")
	os.WriteFile(there, nil, 0o755)
	if programGone(`"`+there+`" link "%1"`) || !programGone(`"`+there+`.old" link "%1"`) || programGone("something else") {
		t.Fatal("wrong")
	}
}
