package diag

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"

	"foxsync/internal/platform"
	"foxsync/internal/state"
)

// Started is called once when the background sync starts. It notes what can only be seen then: that the last run
// ended with a Go crash (the runtime writes that into crash.log; only the fact that it did is used, never what it
// wrote), a program file that differs although the version does not, and on Windows the window-less program missing
// (antivirus programs remove it). It returns a function to call when the run ends.
func (r *Recorder) Started() func() {
	crashed := false
	p := r.path("crash.log")
	if fi, err := os.Stat(p); err == nil && fi.Size() > 0 {
		crashed = true
	}
	// switched off: nothing is looked at, and an old crash is not kept for later
	if r.Active() {
		if crashed {
			r.Record(Obs{Step: StepStart, Code: CodeCrashed})
		}
		if exe, err := os.Executable(); err == nil {
			r.checkProgram(exe, state.RunningVersion)
			if runtime.GOOS == "windows" {
				if _, err := os.Stat(filepath.Join(filepath.Dir(exe), platform.GUIName)); os.IsNotExist(err) {
					r.Record(Obs{Step: StepStart, Code: CodeProgramMissing})
				}
			}
		}
	}
	if unlock, err := r.lock(); err == nil {
		unlock() // the folder exists
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return func() {}
	}
	defer f.Close() // the runtime keeps its own handle
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
	return func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) }
}

func (r *Recorder) checkProgram(exe, version string) {
	f, err := os.Open(exe)
	if err != nil {
		return
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return
	}
	sum := hex.EncodeToString(h.Sum(nil))
	c := r.cache()
	if c.ProgramVersion == version && c.ProgramSum != "" && c.ProgramSum != sum {
		r.Record(Obs{Step: StepStart, Code: CodeProgramChanged})
	}
	unlock, err := r.lock()
	if err != nil {
		return
	}
	defer unlock()
	c = r.cache()
	c.ProgramVersion, c.ProgramSum = version, sum
	r.write("state.json", c)
}
