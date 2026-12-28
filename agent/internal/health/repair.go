package health

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"foxsync/internal/desktop"
	"foxsync/internal/platform"
	"foxsync/internal/release"
	"foxsync/internal/service"
	"foxsync/internal/state"
)

// Repair puts this computer's foxsync right: program files from the signed release of the same version, autostart, menu
// entries, the background sync. Only a person asks for it (a button, `foxsync repair`, the installer): it puts back what
// an antivirus program may have removed. What the person removed with foxsync stays removed. It returns the check as it
// is afterwards; log gets one plain line per thing done.
func Repair(ctx context.Context, env Env, log func(string)) (Report, error) {
	if log == nil {
		log = func(string) {}
	}
	env.fill()
	forget()
	st := env.St
	cfg, err := st.LoadConfig()
	if err != nil {
		return Report{}, err
	}
	if cfg.Server == "" || cfg.DeviceID == "" {
		return Report{}, errors.New("this computer is not set up yet")
	}
	before := Check(env)
	has := func(codes ...string) bool {
		return slices.ContainsFunc(before.Problems, func(p Problem) bool { return slices.Contains(codes, p.Code) })
	}
	var errs []error
	exe := env.Exe
	if runtime.GOOS == "windows" {
		exe = platform.ConsoleExeFor(exe)
	}
	replaced := false
	if has(ProgramMissing, ProgramMismatch) {
		u := &release.Updater{Server: cfg.Server, Current: env.Version, Exe: exe, Floor: st.UpdateFloor, RaiseFloor: st.RaiseUpdateFloor}
		log("Getting foxsync " + env.Version + " again")
		res, err := u.RepairInto(ctx, env.Version, filepath.Dir(exe))
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("the program files could not be put back: %w", err))
		case res.Updated:
			replaced = true
			log("Program files put back")
			_ = st.UpdateHealth(func(n *state.HealthNote) { n.Update = nil })
		}
	}
	if _, err := os.Stat(exe); err != nil { // nothing below can point at a program that is not there
		return Check(env), errors.Join(errs...)
	}
	optOut := service.OptOut(st.Env, "service")
	switch {
	case env.GOOS == "windows":
		// an older install moves from its scheduled task, and a startup entry the person asked for is put back: never one
		// they did not ask for, or switched off
		if moved, err := service.MoveFromTask(st.Env, exe); err != nil {
			errs = append(errs, err)
		} else if moved {
			log("foxsync now starts at sign-in from an ordinary startup entry; the scheduled task is gone")
		} else if s := service.SignInState(st.Env); !s.Task && s.Want && !s.Present && !optOut {
			if err := service.SetSignIn(st.Env, exe, true); err != nil {
				errs = append(errs, fmt.Errorf("start at sign-in could not be put back: %w", err))
			} else {
				log("foxsync starts at sign-in again")
			}
		}
		forget()
	default:
		if on, _ := env.Autostart(); on == "" && !optOut {
			forget()
			if on, _ = env.Autostart(); on == "" {
				if _, err := service.Install(st.Env, exe, service.Options{}); err != nil {
					errs = append(errs, fmt.Errorf("start at sign-in could not be put back: %w", err))
				} else {
					log("foxsync starts at sign-in again")
				}
			}
		}
	}
	noDesktop := service.OptOut(st.Env, "desktop")
	if _, err := desktop.Menu(st.Env, exe, noDesktop); err != nil {
		errs = append(errs, err)
	}
	if _, err := desktop.Ensure(st.Env, exe, noDesktop); err != nil {
		errs = append(errs, fmt.Errorf("the menu entries could not be put back: %w", err))
	}
	if !optOut && !env.IsDaemon {
		// a running background sync restarts onto replaced files by itself; one that keeps failing is started again
		if replaced || has(SyncFailing, ServerUnreachable) {
			if ok, err := service.RestartManaged(st.Env); err != nil {
				errs = append(errs, err)
			} else if ok {
				log("Background sync restarted")
			} else if runtime.GOOS == "windows" {
				if _, err := service.StopBackground(st.Env, exe); err != nil {
					errs = append(errs, err)
				}
			}
		}
		a, err := service.Ensure(st, exe, io.Discard)
		if err != nil {
			errs = append(errs, fmt.Errorf("background sync could not be started: %w", err))
		} else if a == service.ActionInstalled || a == service.ActionStartedUnit || a == service.ActionStartedProc {
			log("Background sync started")
			waitRunning(ctx, st)
		}
	}
	forget()
	return Check(env), errors.Join(errs...)
}

// waitRunning gives a background sync that was just started a moment to take its lock.
func waitRunning(ctx context.Context, st *state.State) {
	for i := 0; i < 50 && ctx.Err() == nil; i++ {
		unlock, err := st.TryLock("daemon.lock")
		if err != nil {
			return
		}
		unlock()
		time.Sleep(100 * time.Millisecond)
	}
}
