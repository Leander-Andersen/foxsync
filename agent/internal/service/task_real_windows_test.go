package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/paths"
)

// The move against the real Task Scheduler, under names of its own: the task "foxsync" is never touched.
func TestMoveWithTheRealTaskScheduler(t *testing.T) {
	was := legacyTaskName
	legacyTaskName = "foxsync-selftest"
	t.Cleanup(func() { legacyTaskName = was })
	t.Setenv("FOXSYNC_HOME", "") // realSystem
	for _, n := range []string{legacyTaskName, TaskName()} {
		if _, err := queryTask(n); err == nil {
			t.Fatalf("the task %s is there already", n)
		}
		n := n
		t.Cleanup(func() { _, _ = schtasks("/Delete", "/TN", n, "/F") })
	}
	dir := t.TempDir()
	env := paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "c"), DataDir: filepath.Join(dir, "d"), XDGConfig: dir}
	exe := filepath.Join(dir, "foxsync.exe")
	if err := os.WriteFile(exe, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	create := func(name string) {
		t.Helper()
		f := filepath.Join(dir, "t.xml")
		if err := os.WriteFile(f, utf16LE(TaskXML(exe, taskUser())), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := schtasks("/Create", "/TN", name, "/XML", f, "/F"); err != nil {
			t.Skipf("this account may not create tasks: %v %s", err, out)
		}
	}
	for _, disabled := range []bool{false, true} {
		create(legacyTaskName)
		if disabled {
			if out, err := schtasks("/Change", "/TN", legacyTaskName, "/DISABLE"); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		}
		if err := os.MkdirAll(env.DataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(taskMarkerPath(env), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if moved, err := MoveTask(env, exe); err != nil || !moved {
			t.Fatalf("disabled %v: moved %v, %v", disabled, moved, err)
		}
		if _, err := queryTask(legacyTaskName); err == nil {
			t.Fatal("the old task is still there")
		}
		xml, err := queryTask(TaskName())
		if err != nil || !ownTask(xml) || !strings.Contains(xml, "foxsync.exe") {
			t.Fatalf("%v\n%s", err, xml)
		}
		if taskDisabled.MatchString(xml) != disabled {
			t.Fatalf("disabled should be %v:\n%s", disabled, xml)
		}
		if moved, err := MoveTask(env, exe); err != nil || moved {
			t.Fatalf("a second time: %v %v", moved, err)
		}
		if _, err := removeTask(env, false); err != nil {
			t.Fatal(err)
		}
		if _, err := queryTask(TaskName()); err == nil {
			t.Fatal("uninstall left the task")
		}
	}
}

// Another account's task, as Windows really shows it, is not ours. Read only.
func TestARealTaskOfAnotherAccountIsNotOurs(t *testing.T) {
	xml, err := queryTask(`\Microsoft\Windows\Defrag\ScheduledDefrag`)
	if err != nil {
		t.Skip("no such task here")
	}
	if ownTask(xml) {
		t.Fatalf("taken for ours:\n%s", xml)
	}
}
