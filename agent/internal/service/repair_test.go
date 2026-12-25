package service

import (
	"errors"
	"testing"

	"foxsync/internal/state"
)

// Something removed the scheduled task (an antivirus program did): a command of the user puts it back, once, and never
// over a task that exists, for an owner who removed it on purpose, or when Task Scheduler does not answer.
func TestRepairPutsAMissingTaskBack(t *testing.T) {
	env, exe, f := installedBefore(t, aliceSID)
	answers := true
	schtasks = func(args ...string) ([]byte, error) {
		if args[1] == "/FO" {
			if !answers {
				return nil, errors.New("exit status 1")
			}
			return []byte("TaskName: other"), nil
		}
		return f.run(args...)
	}
	st := &state.State{Env: env}
	if err := st.SaveConfig(&state.Config{Server: "https://example.org", DeviceID: "d"}); err != nil {
		t.Fatal(err)
	}
	try := func(what string, repaired bool) {
		t.Helper()
		d, err := Repair(st, exe)
		if err != nil || (len(d) > 0) != repaired {
			t.Fatalf("%s: %v %v", what, d, err)
		}
		if _, own := f.tasks[TaskName()]; own != repaired {
			t.Fatalf("%s: tasks %v", what, f.tasks)
		}
	}
	try("the task of the version before is there", false)
	delete(f.tasks, legacyTaskName)
	answers = false
	try("Task Scheduler does not answer", false)
	answers = true
	_ = SetOptOut(env, "service", true)
	try("removed on purpose", false)
	_ = SetOptOut(env, "service", false)
	try("gone", true)
	if d, err := Repair(st, exe); err != nil || len(d) != 0 {
		t.Fatal("repaired twice", d, err)
	}
}
