package service

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"foxsync/internal/paths"
	"foxsync/internal/state"
)

const (
	aliceSID = "S-1-5-21-1-2-3-1001"
	bobSID   = "S-1-5-21-1-2-3-1002"
)

// fakeScheduler is one computer's Task Scheduler: names are shared by every account.
type fakeScheduler struct {
	tasks      map[string]string
	failCreate bool
	ran        []string
}

func (f *fakeScheduler) run(args ...string) ([]byte, error) {
	name := args[2]
	_, there := f.tasks[name]
	fail := func() ([]byte, error) { return []byte("ERROR"), errors.New("exit status 1") }
	switch args[0] {
	case "/Create":
		b, err := os.ReadFile(args[4])
		if err != nil || f.failCreate {
			return fail()
		}
		u := make([]uint16, (len(b)-2)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(b[2+2*i:])
		}
		f.tasks[name] = string(utf16.Decode(u))
		return nil, nil
	}
	if !there {
		return fail()
	}
	switch args[0] {
	case "/Query":
		return []byte(f.tasks[name]), nil
	case "/Delete":
		delete(f.tasks, name)
	case "/Run":
		f.ran = append(f.ran, name)
	case "/Change":
		f.tasks[name] = strings.Replace(f.tasks[name], "<AllowStartOnDemand>true</AllowStartOnDemand>\r\n    <Enabled>true", "<AllowStartOnDemand>true</AllowStartOnDemand>\r\n    <Enabled>false", 1)
	}
	return nil, nil
}

// installedBefore is Alice's computer as the previous version left it: a marker and the task "foxsync" of owner.
func installedBefore(t *testing.T, owner string) (paths.Env, string, *fakeScheduler) {
	env := fakeWindows(t)
	sid := currentSID
	t.Cleanup(func() { currentSID = sid })
	currentSID = func() string { return aliceSID }
	startWait = 0
	exe := filepath.Join(env.Home, "foxsync.exe")
	f := &fakeScheduler{tasks: map[string]string{legacyTaskName: TaskXML(exe, owner)}}
	schtasks = f.run
	if err := os.WriteFile(taskMarkerPath(env), utf16LE(TaskXML(exe, aliceSID)), 0o600); err != nil {
		t.Fatal(err)
	}
	return env, exe, f
}

func TestEachAccountHasItsOwnTaskName(t *testing.T) {
	sid := currentSID
	defer func() { currentSID = sid }()
	currentSID = func() string { return aliceSID }
	alice := TaskName()
	currentSID = func() string { return bobSID }
	if alice == TaskName() || alice != "foxsync-"+aliceSID {
		t.Fatal(alice, TaskName())
	}
	currentSID = func() string { return "" }
	t.Setenv("USERDOMAIN", "DESKTOP")
	t.Setenv("USERNAME", "Alice")
	if n := TaskName(); n != "foxsync-DESKTOP-Alice" { // a backslash would make a folder
		t.Fatal(n)
	}
}

// ensured is Ensure on an enrolled computer; it returns how often a daemon was started directly.
func ensured(t *testing.T, env paths.Env, exe string) int {
	t.Helper()
	st := &state.State{Env: env}
	if err := st.SaveConfig(&state.Config{Server: "https://example.org", DeviceID: "d"}); err != nil {
		t.Fatal(err)
	}
	started := 0
	startProcess = func(paths.Env, string) error { started++; return nil }
	if _, err := Ensure(st, exe, io.Discard); err != nil {
		t.Fatal(err)
	}
	return started
}

// The background sync and the tray only run an installed task: they never move, re-register or delete it.
func TestEnsureLeavesAnInstalledTaskAsItIs(t *testing.T) {
	env, _, f := installedBefore(t, aliceSID)
	old := f.tasks[legacyTaskName]
	moved := filepath.Join(env.Home, "moved", "foxsync.exe") // another path than the registered one
	if err := os.MkdirAll(filepath.Dir(moved), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(moved, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	marker, _ := os.ReadFile(taskMarkerPath(env))
	ensured(t, env, moved)
	if now, _ := os.ReadFile(taskMarkerPath(env)); len(f.tasks) != 1 || f.tasks[legacyTaskName] != old || string(now) != string(marker) {
		t.Fatal("the task was changed", f.tasks)
	}
	if len(f.ran) != 1 || f.ran[0] != legacyTaskName {
		t.Fatal("the old task is not started", f.ran)
	}
}

// A task of this account without its marker (a cleared data folder) is installed: nothing is registered over it.
func TestEnsureDoesNotRegisterOverATaskWithoutItsMarker(t *testing.T) {
	env, exe, f := installedBefore(t, aliceSID)
	if err := os.WriteFile(exe, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(taskMarkerPath(env)); err != nil {
		t.Fatal(err)
	}
	old := f.tasks[legacyTaskName]
	ensured(t, env, exe)
	if len(f.tasks) != 1 || f.tasks[legacyTaskName] != old || len(f.ran) != 1 {
		t.Fatal(f.tasks, f.ran)
	}
}

func TestAnotherAccountsTaskIsNeverTouched(t *testing.T) {
	env, exe, f := installedBefore(t, bobSID) // Bob's install replaced Alice's task
	bobs := f.tasks[legacyTaskName]
	if n := ensured(t, env, exe); n != 1 || len(f.tasks) != 1 || len(f.ran) != 0 {
		t.Fatal("Ensure registers no task, it starts the program", n, f.tasks, f.ran)
	}
	if _, err := QueryTask(); !errors.Is(err, ErrTaskTaken) {
		t.Fatal(err)
	}
	if _, err := Install(env, exe, Options{Method: Task}); err != nil { // foxsync install-service
		t.Fatal(err)
	}
	if f.tasks[TaskName()] == "" || f.tasks[legacyTaskName] != bobs {
		t.Fatal(f.tasks)
	}
	if _, err := Uninstall(env, Options{}); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks) != 1 || f.tasks[legacyTaskName] != bobs {
		t.Fatal(f.tasks)
	}
}

func TestAFailedInstallLeavesTheOldTaskWorking(t *testing.T) {
	env, exe, f := installedBefore(t, aliceSID)
	old := f.tasks[legacyTaskName]
	f.failCreate = true
	if _, err := Install(env, exe, Options{Method: Task}); err == nil {
		t.Fatal("no error")
	}
	if len(f.tasks) != 1 || f.tasks[legacyTaskName] != old {
		t.Fatal(f.tasks)
	}
	if err := startTask(); err != nil || len(f.ran) != 1 || f.ran[0] != legacyTaskName {
		t.Fatal("the old task is not started", err, f.ran)
	}
	if xml, err := QueryTask(); err != nil || xml != old {
		t.Fatal("doctor does not see the old task", err)
	}
}

func TestInstallAndUninstallRemoveTheOwnOldTask(t *testing.T) {
	env, exe, f := installedBefore(t, aliceSID)
	if _, err := Install(env, exe, Options{Method: Task}); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks) != 1 || f.tasks[TaskName()] == "" {
		t.Fatal(f.tasks)
	}
	f.tasks[legacyTaskName] = TaskXML(exe, aliceSID)
	if _, err := Uninstall(env, Options{}); err != nil || len(f.tasks) != 0 {
		t.Fatal(err, f.tasks)
	}
}
