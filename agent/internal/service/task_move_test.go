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

func TestTheOldTaskMovesToThisAccountsName(t *testing.T) {
	env, exe, f := installedBefore(t, aliceSID)
	if moved, err := MoveTask(env, exe); err != nil || !moved {
		t.Fatal(moved, err)
	}
	if len(f.tasks) != 1 || f.tasks[TaskName()] == "" || len(f.ran) != 0 {
		t.Fatal(f.tasks, f.ran)
	}
	if moved, err := MoveTask(env, exe); err != nil || moved {
		t.Fatal("moved twice", moved, err)
	}
}

func TestAnotherAccountsTaskIsNeverTouched(t *testing.T) {
	env, exe, f := installedBefore(t, bobSID) // Bob's install replaced Alice's task
	bobs := f.tasks[legacyTaskName]
	st := &state.State{Env: env}
	if err := st.SaveConfig(&state.Config{Server: "https://example.org", DeviceID: "d"}); err != nil {
		t.Fatal(err)
	}
	startProcess = func(paths.Env, string) error { return nil }
	if _, err := Ensure(st, exe, io.Discard); err != nil {
		t.Fatal(err)
	}
	if f.tasks[TaskName()] == "" || len(f.ran) != 1 || f.ran[0] != TaskName() {
		t.Fatal("Alice did not get a task of her own", f.tasks, f.ran)
	}
	if _, err := Install(env, exe, Options{Method: Task}); err != nil {
		t.Fatal(err)
	}
	if _, err := Uninstall(env, Options{}); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks) != 1 || f.tasks[legacyTaskName] != bobs {
		t.Fatal(f.tasks)
	}
}

func TestAFailedMoveLeavesTheOldTaskWorking(t *testing.T) {
	env, exe, f := installedBefore(t, aliceSID)
	old := f.tasks[legacyTaskName]
	f.failCreate = true
	if _, err := MoveTask(env, exe); err == nil {
		t.Fatal("no error")
	}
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

func TestASwitchedOffTaskStaysSwitchedOff(t *testing.T) {
	env, exe, f := installedBefore(t, aliceSID)
	f.tasks[legacyTaskName] = strings.Replace(f.tasks[legacyTaskName], "<Hidden>", "<Enabled>false</Enabled><Hidden>", 1)
	if _, err := MoveTask(env, exe); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks) != 1 || !taskDisabled.MatchString(f.tasks[TaskName()]) || !strings.Contains(f.tasks[TaskName()], "<Enabled>false</Enabled>") {
		t.Fatal(f.tasks)
	}
}
