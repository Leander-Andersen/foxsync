package service

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/paths"
)

func TestTaskXMLIsWellFormedAndPerUser(t *testing.T) {
	exe := `C:\Users\Alice & Co\AppData\Local\foxsync\foxsync.exe`
	x := TaskXML(exe, `DESKTOP\Alice`)
	body := strings.Replace(x, `encoding="UTF-16"`, `encoding="UTF-8"`, 1)
	var v struct {
		Command  string `xml:"Actions>Exec>Command"`
		Args     string `xml:"Actions>Exec>Arguments"`
		RunLevel string `xml:"Principals>Principal>RunLevel"`
		Logon    string `xml:"Triggers>LogonTrigger>UserId"`
	}
	if err := xml.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("not well formed: %v\n%s", err, x)
	}
	if v.Command != exe || v.Args != "daemon" {
		t.Fatalf("action: %q %q", v.Command, v.Args)
	}
	if v.RunLevel != "LeastPrivilege" {
		t.Fatalf("must not need administrator: %q", v.RunLevel)
	}
	if v.Logon != `DESKTOP\Alice` {
		t.Fatalf("logon trigger user: %q", v.Logon)
	}
}

func TestUTF16LEHasBOM(t *testing.T) {
	b := utf16LE("a\nb")
	want := []byte{0xFF, 0xFE, 'a', 0, '\r', 0, '\n', 0, 'b', 0}
	if string(b) != string(want) {
		t.Fatalf("% x", b)
	}
}

func TestTaskInstallUnderFoxsyncHomeNeverCallsSchtasks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home)
	env := paths.Env{Home: home, DataDir: filepath.Join(home, "data")}
	called := false
	old := schtasks
	schtasks = func(...string) ([]byte, error) { called = true; return nil, nil }
	defer func() { schtasks = old }()

	exe := filepath.Join(home, "foxsync.exe")
	r, err := Install(env, exe, Options{Method: Task})
	if err != nil || r.Method != Task {
		t.Fatalf("%v %v", r, err)
	}
	if called {
		t.Fatal("Task Scheduler was touched under FOXSYNC_HOME")
	}
	if InstalledMethod(env) != Task {
		t.Fatal("marker missing")
	}
	// the same program: nothing to refresh; a moved program: refreshed
	if ch, err := RefreshTask(env, exe); err != nil || ch {
		t.Fatalf("unchanged exe: %v %v", ch, err)
	}
	if ch, err := RefreshTask(env, filepath.Join(home, "moved", "foxsync.exe")); err != nil || !ch {
		t.Fatalf("moved exe: %v %v", ch, err)
	}
	done, err := Uninstall(env, Options{})
	if err != nil || len(done) == 0 {
		t.Fatalf("uninstall: %v %v", done, err)
	}
	if _, err := os.Stat(taskMarkerPath(env)); err == nil {
		t.Fatal("marker left behind")
	}
}
