package diag

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"

	"foxsync/internal/platform"
	"foxsync/internal/state"
)

// Started is called once when the background sync starts. It notes what can only be seen then: that the last run
// ended with a Go crash (the runtime writes that into crash.log; only the fact that it did is used, never what it
// wrote), a program file that differs although the version does not, and on Windows the window-less program missing
// (antivirus programs remove it). It returns a function to call when the run ends.
func (r *Recorder) Started() func() {
	p := r.path("crash.log")
	// switched off: nothing is looked at, and a crash from before the yes that holds now is not reported
	if c := r.cache(); c.active() {
		if fi, err := os.Stat(p); err == nil && fi.Size() > 0 && fi.ModTime().UnixMilli() >= c.Since {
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
	r.stopWatching()
	r.Watch()
	return r.stopWatching
}

// The yes under which the runtime writes a crash into crash.log ("": it does not).
var (
	watchMu sync.Mutex
	watched string
)

// Watch keeps a copy of a crash trace in crash.log while there is a yes, and only then. The background sync calls it
// between rounds: it follows an answer given while it runs.
func (r *Recorder) Watch() {
	watchMu.Lock()
	defer watchMu.Unlock()
	yes := ""
	if c := r.cache(); c.active() {
		yes = fmt.Sprint(r.path(""), c.Account, c.Answered)
	}
	p := r.path("crash.log")
	if yes == "" {
		if watched != "" {
			_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
			watched = ""
		}
		_ = os.Remove(p)
		return
	}
	if yes == watched {
		return
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close() // the runtime keeps its own handle
	if debug.SetCrashOutput(f, debug.CrashOptions{}) == nil {
		watched = yes
	}
}

func (r *Recorder) stopWatching() {
	watchMu.Lock()
	defer watchMu.Unlock()
	if watched != "" {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		watched = ""
	}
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
	file := filepath.Base(exe)
	if was, seen := r.cache().Programs[file]; seen && was.Version == version && was.Sum != sum {
		r.Record(Obs{Step: StepStart, Code: CodeProgramChanged})
	} else if seen && was.Version != version {
		// the new version runs: the last step of an update
		r.Stage(Stage{Step: DetailUpdateRestart, Result: ResultOK})
	}
	unlock, err := r.lock()
	if err != nil {
		return
	}
	defer unlock()
	c := r.cache()
	if !c.active() {
		return
	}
	if c.Programs == nil {
		c.Programs = map[string]program{}
	}
	c.Programs[file] = program{Version: version, Sum: sum}
	_ = r.write("state.json", c)
}
