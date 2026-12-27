package desktop

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"foxsync/internal/paths"
)

func TestWithLinkDefaultKeepsTheRestOfTheList(t *testing.T) {
	const ours = "x-scheme-handler/foxsync=foxsync-link.desktop"
	for list, want := range map[string]string{
		"":                                       "[Default Applications]\n" + ours + "\n",
		"[Added Associations]\na/b=c.desktop;\n": "[Added Associations]\na/b=c.desktop;\n[Default Applications]\n" + ours + "\n",
		"[Default Applications]\ntext/html=f.desktop\n[Added Associations]\n": "[Default Applications]\n" + ours + "\ntext/html=f.desktop\n[Added Associations]\n",
		"[Default Applications]\nx-scheme-handler/foxsync=other.desktop\n":    "[Default Applications]\nx-scheme-handler/foxsync=other.desktop\n",
	} {
		got := withLinkDefault(list, true)
		if got != want {
			t.Errorf("on %q: %q", list, got)
		}
		if off := withLinkDefault(got, false); strings.Contains(off, ours) || strings.Contains(list, "other") && off != list {
			t.Errorf("off %q: %q", got, off)
		}
	}
}

func TestLinkEntryIsInstalledEnsuredAndRemoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the registry: check-windows --setup")
	}
	h := t.TempDir()
	env := paths.Env{Home: h, DataDir: filepath.Join(h, "share", "foxsync"), XDGConfig: filepath.Join(h, "config")}
	exe := "/opt/x y/foxsync"
	if _, err := Install(env, exe, false); err != nil {
		t.Fatal(err)
	}
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	entry := read(linkEntryPath(env))
	for _, want := range []string{`Exec="/opt/x y/foxsync" link %u`, "MimeType=x-scheme-handler/foxsync;", "NoDisplay=true"} {
		if !strings.Contains(entry, want) {
			t.Errorf("no %q in %q", want, entry)
		}
	}
	list := filepath.Join(env.XDGConfig, "mimeapps.list")
	if !strings.Contains(read(list), "x-scheme-handler/foxsync=foxsync-link.desktop") {
		t.Fatal("not the default for the link")
	}
	// an install from before the link: only the link is added, the person's menu entry stays
	os.Remove(linkEntryPath(env))
	os.WriteFile(appEntryPath(env), []byte("mine"), 0o644)
	if _, err := Ensure(env, exe, false); err != nil {
		t.Fatal(err)
	}
	if read(linkEntryPath(env)) == "" || read(appEntryPath(env)) != "mine" {
		t.Fatal("ensure")
	}
	if _, err := Remove(env, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(linkEntryPath(env)); err == nil || strings.Contains(read(list), "foxsync") {
		t.Fatal("not removed")
	}
}

func TestLinkCommand(t *testing.T) {
	dir := `C:\Users\Alice\AppData\Local\foxsync`
	cmd := LinkCommandFor(dir + `\foxsyncw.exe`)
	if cmd != `"`+dir+`\foxsyncw.exe" link "%1"` {
		t.Fatal(cmd)
	}
	for c, want := range map[string]bool{cmd: true, `"C:\Program Files\foxsync\foxsyncw.exe" link "%1"`: false, "": false, dir + `\foxsyncw.exe link`: false} {
		if commandIn(c, dir) != want {
			t.Errorf("%q: %v", c, !want)
		}
	}
}
