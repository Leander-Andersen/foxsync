package service

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// A stand-in background sync in its own process: it holds daemon.lock and writes daemon.pid like the real one, and
// with STOP_HELPER=polite it exits when asked.
func TestMain(m *testing.M) {
	mode := os.Getenv("STOP_HELPER")
	if mode == "" {
		os.Exit(m.Run())
	}
	dir := os.Getenv("STOP_HELPER_DIR")
	env := paths.Env{DataDir: dir, ConfigDir: dir + "-config"}
	unlock, err := (&state.State{Env: env}).TryLock("daemon.lock")
	if err != nil {
		os.Exit(3)
	}
	defer unlock()
	_ = os.WriteFile(filepath.Join(env.DataDir, "daemon.pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if mode == "polite" && StopRequested(env) {
			_ = os.WriteFile(filepath.Join(env.DataDir, "left-orderly"), nil, 0o600)
			return
		}
	}
}

// fakeWindows makes the package behave as on Windows, with a "real system" and a Task Scheduler that does nothing.
func fakeWindows(t *testing.T) paths.Env {
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", "")
	env := paths.Env{Home: home, XDGConfig: filepath.Join(home, "cfg"), ConfigDir: filepath.Join(home, "cfg", "foxsync"), DataDir: filepath.Join(home, "data")}
	if err := os.MkdirAll(env.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	g, s, w, h, k, p, ru := goos, schtasks, startWait, stopHard, killOwn, startProcess, running
	t.Cleanup(func() { goos, schtasks, startWait, stopHard, killOwn, startProcess, running = g, s, w, h, k, p, ru })
	if runtime.GOOS != "windows" {
		running = func(e paths.Env) bool { return !gone(e) }
	}
	goos, startWait, stopHard = "windows", 300*time.Millisecond, 5*time.Second
	schtasks = func(...string) ([]byte, error) { return nil, nil }
	return env
}

// helper starts the stand-in and waits until it holds the lock.
func helper(t *testing.T, env paths.Env, mode string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "STOP_HELPER="+mode, "STOP_HELPER_DIR="+env.DataDir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }() // a zombie would still count as a process
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
	for end := time.Now().Add(10 * time.Second); !running(env); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Skip("the helper's lock cannot be seen on this system")
		}
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(env.DataDir, "daemon.pid")); err == nil {
			break
		}
	}
	return cmd
}

func TestUninstallStopsTheRunningBackgroundSync(t *testing.T) {
	env := fakeWindows(t)
	helper(t, env, "polite") // runs, with no task marker: one that restarted itself is found the same way
	done, err := Uninstall(env, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if running(env) || !strings.Contains(strings.Join(done, "\n"), "stopped the background sync") {
		t.Fatalf("still running or not said: %q", done)
	}
	if _, err := os.Stat(filepath.Join(env.DataDir, "left-orderly")); err != nil {
		t.Fatal("it was not asked to exit")
	}
	if StopRequested(env) {
		t.Fatal("the request was left behind")
	}
}

func TestABackgroundSyncThatDoesNotExitIsEnded(t *testing.T) {
	env := fakeWindows(t)
	stopHard = 500 * time.Millisecond
	helper(t, env, "deaf")
	stopped, err := StopBackground(env, os.Args[0])
	if err != nil || !stopped || running(env) {
		t.Fatalf("stopped=%v err=%v", stopped, err)
	}
}

func TestOnlyOurOwnProgramIsEnded(t *testing.T) {
	env := fakeWindows(t)
	stopHard = 300 * time.Millisecond
	helper(t, env, "deaf")
	other := filepath.Join(env.Home, "elsewhere", filepath.Base(os.Args[0]))
	if _, err := StopBackground(env, other); err == nil || !running(env) {
		t.Fatalf("a process that runs another program was ended (err %v)", err)
	}
}

func TestAnotherStartMethodStopsTheRunningBackgroundSync(t *testing.T) {
	env := fakeWindows(t)
	if err := os.WriteFile(taskMarkerPath(env), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	helper(t, env, "polite")
	if _, err := Install(env, filepath.Join(env.Home, "foxsync.exe"), Options{Method: Autostart}); err != nil {
		t.Fatal(err)
	}
	if running(env) || InstalledMethod(env) != Autostart {
		t.Fatalf("running=%v method=%s", Running(env), InstalledMethod(env))
	}
}

// schtasks /Run succeeds although nothing starts when the user is not signed in at the desktop.
func TestStartedIsOnlySaidWhenItRuns(t *testing.T) {
	env := fakeWindows(t)
	exe := filepath.Join(env.Home, "foxsync.exe")
	r, err := Install(env, exe, Options{Method: Task})
	if err != nil {
		t.Fatal(err)
	}
	said := strings.Join(r.Detail, "\n")
	if strings.Contains(said, "and started") || !strings.Contains(said, "next sign-in") {
		t.Fatalf("%q", said)
	}
	started := 0
	startProcess = func(paths.Env, string) error { started++; return nil }
	st := &state.State{Env: env}
	if err := st.SaveConfig(&state.Config{Server: "https://example.org", DeviceID: "d"}); err != nil {
		t.Fatal(err)
	}
	if a, err := Ensure(st, exe, io.Discard); err != nil || a != ActionStartedProc || started != 1 {
		t.Fatalf("no fallback: %q %v, %d starts", a, err, started)
	}
	helper(t, env, "polite")
	if r, err = Install(env, exe, Options{Method: Task}); err != nil || !strings.Contains(strings.Join(r.Detail, "\n"), "registered and started") {
		t.Fatalf("%v %v", r, err)
	}
}

func TestWindowsMessagesHaveNoLinuxWords(t *testing.T) {
	env := fakeWindows(t)
	_, err := Install(env, filepath.Join(env.Home, "foxsync.exe"), Options{Method: "x"})
	if err == nil || strings.Contains(err.Error(), "cron") || strings.Contains(err.Error(), "systemd") {
		t.Fatal(err)
	}
}

// A start that still waits for the lock of the one being stopped leaves too, it does not take over from it.
func TestStopWhileAStartWaits(t *testing.T) {
	for i := 14; i < 22; i++ { // it frees the lock just between two looks of the one who stops
		env := fakeWindows(t)
		st := &state.State{Env: env}
		old, err := st.TryLock("daemon.lock")
		if err != nil {
			t.Fatal(err)
		}
		go func() { // the old one leaves when asked, a moment later
			for !StopRequested(env) {
				time.Sleep(5 * time.Millisecond)
			}
			time.Sleep(time.Duration(200+i*11) * time.Millisecond)
			old()
		}()
		ran := make(chan bool, 1)
		go func() { // the first lines of the background sync
			unlock, err := st.InstanceLock("daemon.lock", state.InstanceWait, func() bool { return StopRequested(env) })
			if err != nil {
				ran <- false
				return
			}
			ran <- !StopRequested(env)
			unlock()
		}()
		time.Sleep(20 * time.Millisecond)
		if stopped, err := StopBackground(env, "x"); err != nil || !stopped {
			t.Fatal(stopped, err)
		}
		if <-ran {
			t.Fatalf("try %d: stopped, and the waiting one runs", i)
		}
	}
}
