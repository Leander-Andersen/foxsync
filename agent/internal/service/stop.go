package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
	"foxsync/internal/state"
)

// Stopping the background sync (DESIGN section 52.8). Removing a scheduled task does not end what the task started,
// and after an update the program is outside the task anyway, so it is asked through a file in the data folder and
// found through the lock it holds.

const (
	stopFile = "daemon.stop"
	// a request older than this was left behind by a program that died while waiting
	stopValid = 2 * time.Minute
)

// StopSoft is how long the background sync lets the work in hand finish before it cancels it; StopHard how long the
// one who asks waits before ending the process.
const StopSoft = 30 * time.Second

var (
	stopHard = StopSoft + 20*time.Second
	stopPoll = 200 * time.Millisecond
	// goos, startWait and killOwn are replaced in tests.
	goos      = runtime.GOOS
	startWait = 10 * time.Second
	killOwn   = platform.KillOwn
)

// StopRequested says whether the background sync was asked to exit.
func StopRequested(env paths.Env) bool {
	fi, err := os.Stat(filepath.Join(env.DataDir, stopFile))
	return err == nil && time.Since(fi.ModTime()) < stopValid
}

// Running says whether the background sync holds its lock. It never takes it.
func Running(env paths.Env) bool {
	return platform.ProbeLock(filepath.Join(env.DataDir, "daemon.lock")) == platform.LockHeld
}

// running is Running, replaced in tests (some Linux containers do not list locks).
var running = Running

// waitRunning waits a short, bounded time for a background sync that was just started to take its lock.
func waitRunning(env paths.Env) bool {
	for end := time.Now().Add(startWait); ; time.Sleep(stopPoll) {
		if running(env) {
			return true
		}
		if !time.Now().Before(end) {
			return false
		}
	}
}

// gone says that no background sync holds the lock. Unlike Running it takes the lock for an instant, because Windows
// cannot say "free" otherwise; only use it on a program that is being stopped.
func gone(env paths.Env) bool {
	if _, err := os.Stat(filepath.Join(env.DataDir, "daemon.lock")); err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	unlock, err := (&state.State{Env: env}).TryLock("daemon.lock")
	if err != nil {
		return false
	}
	unlock()
	return true
}

// StopBackground asks the running background sync to exit, waits for it, and ends it when it does not. exe is this
// program: only a process that runs it, as this user, is ever ended. It reports whether one was running.
func StopBackground(env paths.Env, exe string) (bool, error) {
	if gone(env) {
		return false, nil
	}
	req := filepath.Join(env.DataDir, stopFile)
	if err := fsutil.WriteFileAtomic(req, []byte("foxsync asks the background sync to exit\n"), 0o600); err != nil {
		return false, err
	}
	defer os.Remove(req)
	wait := func(d time.Duration) bool {
		for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(stopPoll) {
			if gone(env) {
				return true
			}
		}
		return gone(env)
	}
	if wait(stopHard) {
		return true, nil
	}
	b, err := os.ReadFile(filepath.Join(env.DataDir, "daemon.pid"))
	if err != nil {
		return false, fmt.Errorf("the background sync did not exit and its process number is not known: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 || pid == os.Getpid() {
		return false, fmt.Errorf("the background sync did not exit and its process number is not usable")
	}
	if err := killOwn(pid, exe); err != nil {
		return false, fmt.Errorf("the background sync did not exit and was not ended: %w", err)
	}
	if !wait(5 * time.Second) {
		return false, errors.New("the background sync is still running")
	}
	return true, nil
}
