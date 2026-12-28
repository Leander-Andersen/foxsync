package doctor

import (
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/service"
)

// Windows: a removed foxsyncw.exe is a FAIL that says what may have happened and how to put it back.
func TestAMissingBackgroundProgramFails(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.GOOS = "windows"
	dir := t.TempDir()
	r.env.Exe = filepath.Join(dir, "foxsync.exe")
	write(t, r.env.Exe, "")
	x := r.want(r.run(), "install.background_program", Fail)
	if !strings.Contains(x.Message, "missing") || !strings.Contains(x.Message, "antivirus") || !strings.Contains(x.Fix, "protection history") || !strings.Contains(x.Fix, "foxsync update") {
		t.Fatalf("%+v", x)
	}
	write(t, filepath.Join(dir, "foxsyncw.exe"), "")
	r.want(r.run(), "install.background_program", Pass)
}

// Another account took the shared task name: doctor says so and names the fix.
func TestATaskTakenByAnotherAccountIsSaid(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.GOOS = "windows"
	t.Setenv("FOXSYNC_HOME", "")
	write(t, filepath.Join(r.st.Env.DataDir, "task.xml"), "")
	r.env.Autostart = func() (string, string) {
		return autostartState(r.st.Env, "windows", func() (string, error) { return "", service.ErrTaskTaken })
	}
	x := r.want(r.run(), "install.autostart", Warn)
	if !strings.Contains(x.Message, "another account") || !strings.Contains(x.Fix, "foxsync install-service") {
		t.Fatalf("%+v", x)
	}
}

// A task that starts a program which was moved or removed does not start anything.
func TestATaskOfAMissingProgramIsSaid(t *testing.T) {
	r := newRig(t)
	r.healthy()
	r.env.GOOS = "windows"
	t.Setenv("FOXSYNC_HOME", "")
	write(t, filepath.Join(r.st.Env.DataDir, "task.xml"), "")
	exe := filepath.Join(t.TempDir(), "R&D", "foxsyncw.exe")
	r.env.Autostart = func() (string, string) {
		return autostartState(r.st.Env, "windows", func() (string, error) { return "<Command>" + strings.ReplaceAll(exe, "&", "&amp;") + "</Command>", nil })
	}
	if x := r.want(r.run(), "install.autostart", Warn); !strings.Contains(x.Message, "not there") || !strings.Contains(x.Message, "R&D") {
		t.Fatalf("%+v", x)
	}
	write(t, exe, "")
	r.want(r.run(), "install.autostart", Pass)
}
