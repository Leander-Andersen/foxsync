package service

import (
	"errors"

	"foxsync/internal/state"
)

// Repair puts a scheduled task back that is gone although this computer had one (an antivirus program took it, or a
// clean-up tool). Only a command the user runs may call it: the background sync never registers a task by itself
// (DESIGN section 81). It reports what it did, nil when nothing was missing. A computer that is not set up, is paused,
// or whose owner removed the service on purpose is left alone, and so is a task that exists in any form.
func Repair(st *state.State, exe string) ([]string, error) {
	cfg, err := st.LoadConfig()
	if err != nil {
		return nil, err
	}
	if goos != "windows" || !realSystem() || cfg.Server == "" || cfg.DeviceID == "" || st.UserPaused() || OptOut(st.Env, "service") {
		return nil, nil
	}
	if _, err := QueryTask(); err == nil || !taskMissing() {
		return nil, nil
	}
	if err := checkExe(exe); err != nil {
		return nil, err
	}
	r, err := Install(st.Env, exe, Options{Method: Task})
	if err != nil {
		return nil, errors.Join(errors.New("the scheduled task of the background sync could not be put back"), err)
	}
	return r.Detail, nil
}

// taskMissing says whether the task is really gone: Task Scheduler answers for other tasks but does not have this one.
// When Task Scheduler itself does not answer, nothing is known and nothing is registered.
func taskMissing() bool {
	if _, err := schtasks("/Query", "/FO", "LIST"); err != nil {
		return false
	}
	_, err := queryTask(TaskName())
	return err != nil
}
