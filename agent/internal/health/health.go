// Package health is the one answer to "does foxsync on this computer work?". The background sync, the tray, the local
// page, `foxsync status`, `foxsync doctor` and the report to the server all use Check. It only reads; Repair and Send
// are the two things here that change something.
package health

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"foxsync/internal/diag"
	"foxsync/internal/discover"
	"foxsync/internal/platform"
	"foxsync/internal/policy"
	"foxsync/internal/service"
	"foxsync/internal/state"
)

// Level of a report or of one problem.
type Level string

const (
	OK        Level = "ok"
	Attention Level = "attention"
	Broken    Level = "broken"
)

// The listed codes. They are what the server is told (worker/src/health.ts and ui/src/health.ts hold the same list).
const (
	ProgramMissing     = "program_missing"
	ProgramMismatch    = "program_mismatch"
	SyncStopped        = "sync_stopped"
	SignedOut          = "signed_out"
	UpdateRequired     = "update_required"
	SyncFailing        = "sync_failing"
	ServerUnreachable  = "server_unreachable"
	UpdateFailed       = "update_failed"
	UpdateWaiting      = "update_waiting"
	AutostartOff       = "autostart_off"
	Paused             = "paused"
	NoKey              = "no_key"
	QuotaFull          = "quota_full"
	ProfileConflict    = "profile_conflict"
	ProfileUnsent      = "profile_unsent"
	ProfileBrowserOpen = "profile_browser_open"
)

// Codes is every code, worst first.
var Codes = []string{ProgramMissing, ProgramMismatch, SignedOut, UpdateRequired, SyncStopped, NoKey, ServerUnreachable,
	SyncFailing, UpdateFailed, UpdateWaiting, AutostartOff, QuotaFull, Paused, ProfileConflict, ProfileUnsent, ProfileBrowserOpen}

// SwitchedOff is the why of SyncStopped when the person turned the background sync off.
const SwitchedOff = "switched_off"

func levelOf(code string) Level {
	switch code {
	case ProgramMissing, ProgramMismatch, SyncStopped, SignedOut, UpdateRequired:
		return Broken
	}
	return Attention
}

// What a button can do about a problem.
const (
	ActRepair      = "repair"
	ActRetryUpdate = "retry_update"
	ActRetrySync   = "retry_sync"
)

// Problem is one thing that is not right.
type Problem struct {
	Code  string `json:"code"`
	Level Level  `json:"level"`
	Since int64  `json:"since,omitempty"` // unix ms
	Why   string `json:"why,omitempty"`   // a listed code of internal/diag
	Text  string `json:"text"`
	Fix   string `json:"fix"`
	// Action: what foxsync can do itself ("" nothing)
	Action string `json:"action,omitempty"`
}

// Report is the whole answer: Level is that of the worst problem.
type Report struct {
	Level    Level     `json:"level"`
	Problems []Problem `json:"problems"`
}

// Env is what Check looks at; the zero values are the real computer.
type Env struct {
	St      *state.State
	Exe     string // the path this program was started from
	Version string
	GOOS    string
	// IsDaemon: the caller is the background sync, so it runs.
	IsDaemon  bool
	Now       func() time.Time
	VersionOf func(path string) string
	Autostart func() (on, off string)
}

func (e *Env) fill() {
	if e.GOOS == "" {
		e.GOOS = runtime.GOOS
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	if e.VersionOf == nil {
		e.VersionOf = versionOf
	}
	if e.Autostart == nil {
		e.Autostart = func() (string, string) { return cachedAutostart(e.St, e.GOOS) }
	}
}

// How long something has to last before it is worth saying.
const (
	unreachableAfter = 5 * time.Minute
	offlineUpdate    = time.Hour
	waitingUpdate    = 24 * time.Hour
	heldProfile      = 24 * time.Hour
)

// Check looks at this computer. A computer that is not set up has nothing to report.
func Check(env Env) Report {
	env.fill()
	rep := Report{Level: OK, Problems: []Problem{}}
	st := env.St
	cfg, err := st.LoadConfig()
	if err != nil || cfg.Server == "" || cfg.DeviceID == "" {
		return rep
	}
	now := env.Now()
	add := func(code, why string, since int64, text, fix, action string) {
		rep.Problems = append(rep.Problems, Problem{Code: code, Level: levelOf(code), Why: why, Since: since, Text: text, Fix: fix, Action: action})
	}

	checkPrograms(&env, add)

	note := st.Health()
	rejected := st.Rejected()
	if rejected {
		add(SignedOut, "", 0, "The server no longer accepts this computer.", "Connect it again: open foxsync and press Connect this computer again.", "")
	}
	if ring, err := st.KeyringReadOnly(); err == nil && len(ring) == 0 { // read only: Check changes nothing, doctor relies on that
		add(NoKey, "", 0, "This computer has no encryption key yet.", "Finish the setup: open foxsync.", "")
	}
	paused := st.UserPaused() || st.AccountPaused()
	if paused {
		add(Paused, "", 0, "Syncing is paused.", "Press Resume to sync again.", "")
	}
	running := env.IsDaemon
	if !running {
		if unlock, err := st.TryLock("daemon.lock"); errors.Is(err, state.ErrLocked) {
			running = true
		} else if err == nil {
			unlock()
		}
	}
	optOut := service.OptOut(st.Env, "service")
	switch {
	case !running && optOut:
		// the person's own doing: said, but not a fault
		add(SyncStopped, SwitchedOff, 0, "Background sync is turned off, so this computer does not sync by itself.", "Turn it on under Settings.", "")
		rep.Problems[len(rep.Problems)-1].Level = Attention
	case !running:
		add(SyncStopped, "", 0, "Background sync is not running.", "Repair starts it.", ActRepair)
	}
	quiet := env.GOOS == "windows" && service.Unwanted(st.Env)
	if on, _ := env.Autostart(); on == "" && !optOut && !quiet {
		add(AutostartOff, "", 0, "foxsync does not start when you sign in.", "Repair puts that back.", ActRepair)
	}
	if q := st.QuotaNote(now, 25*time.Hour); q != nil {
		if q.Quota == "agent_too_old" {
			add(UpdateRequired, "", q.At, "This computer must update before it can sync changes.", "Press Try again to update now.", ActRetryUpdate)
		} else {
			add(QuotaFull, "", q.At, q.Message, "Delete profiles you no longer need, or ask your administrator.", "")
		}
	}
	if t := note.ServerFailSince; t != 0 && !rejected && now.Sub(time.UnixMilli(t)) >= unreachableAfter {
		add(ServerUnreachable, "", t, "The server cannot be reached.", "Check the internet connection. foxsync goes on by itself.", ActRetrySync)
	}
	if u := note.Update; u != nil && u.Running == env.Version {
		network := u.Why == word(diag.CodeOffline) || u.Why == word(diag.CodeTimeout)
		// a program file that is missing is already said; the update that failed for it is not a second fault
		gone := (u.Why == word(diag.CodeProgramMissing) || u.Why == word(diag.CodeFileMissing)) &&
			slices.ContainsFunc(rep.Problems, func(p Problem) bool { return p.Code == ProgramMissing })
		if !gone && (!network || now.Sub(time.UnixMilli(u.Since)) >= offlineUpdate) {
			fix := "Press Try again. If it stays, tell your administrator."
			if u.Why == word(diag.CodeBlocked) {
				fix = antivirusAdvice
			}
			add(UpdateFailed, u.Why, u.Since, "The last update did not work: "+whyWords(u.Why)+".", fix, ActRetryUpdate)
		}
	}
	if t := note.UpdateWaitingSince; t != 0 && note.UpdateWaitingFor == env.Version && now.Sub(time.UnixMilli(t)) >= waitingUpdate {
		add(UpdateWaiting, "", t, "An update has waited for more than a day.", "Press Try again to install it now.", ActRetryUpdate)
	}
	if !paused && !rejected {
		checkProfiles(st, cfg, note, now, add)
	}

	since := loadSince(st)
	for i := range rep.Problems {
		if p := &rep.Problems[i]; p.Since == 0 {
			p.Since = since[p.Code]
		}
	}
	slices.SortStableFunc(rep.Problems, func(a, b Problem) int { return slices.Index(Codes, a.Code) - slices.Index(Codes, b.Code) })
	for _, p := range rep.Problems {
		if p.Level == Broken {
			rep.Level = Broken
		} else if rep.Level == OK {
			rep.Level = Attention
		}
	}
	return rep
}

type adder func(code, why string, since int64, text, fix, action string)

const antivirusAdvice = "If your security program warned about foxsync, tell your administrator before allowing it."

// checkPrograms: the program files are there and, on Windows, both of one version.
func checkPrograms(env *Env, add adder) {
	if env.Exe == "" {
		return
	}
	console := env.Exe
	files := []string{console}
	if env.GOOS == "windows" {
		console = platform.ConsoleExeFor(env.Exe)
		files = []string{console, filepath.Join(filepath.Dir(console), platform.GUIName)}
	}
	var missing []string
	for _, f := range files {
		if _, err := os.Stat(f); errors.Is(err, os.ErrNotExist) {
			missing = append(missing, filepath.Base(f))
		}
	}
	if len(missing) > 0 {
		text := "The program file %s is missing. An antivirus program probably removed it."
		if len(missing) > 1 {
			text = "The program files %s are missing. An antivirus program probably removed them."
		}
		add(ProgramMissing, "", 0, fmt.Sprintf(text, strings.Join(missing, " and ")), antivirusAdvice+" Repair puts it back.", ActRepair)
		return
	}
	if len(files) == 2 {
		a, b := env.VersionOf(files[0]), env.VersionOf(files[1])
		if a != "" && b != "" && a != b {
			add(ProgramMismatch, "", 0, "The two foxsync programs are not the same version.", "Repair puts that right.", ActRepair)
		}
	}
}

func checkProfiles(st *state.State, cfg *state.Config, note state.HealthNote, now time.Time, add adder) {
	for _, m := range cfg.Mappings {
		c := note.Copies[m.Key()]
		name := m.LogicalName
		if name == "" {
			name = filepath.Base(m.Path)
		}
		browser := discover.BrowserTitle(m.Family)
		// a server that does not answer is said once, not again for every profile
		offline := note.ServerFailSince != 0 && (c.Why == word(diag.CodeOffline) || c.Why == word(diag.CodeTimeout))
		if c.FailSince != 0 && !offline {
			add(SyncFailing, c.Why, c.FailSince, fmt.Sprintf("%q did not sync: %s.", name, whyWords(c.Why)), "Press Try again.", ActRetrySync)
		}
		if c.Conflicts > 0 {
			add(ProfileConflict, "", 0, fmt.Sprintf("%q has conflicts to choose.", name), "Open Conflicts.", "")
		}
		for _, layer := range policy.LayerNames(m.Family) {
			if slices.ContainsFunc(st.Skipped(m.Key(), layer), func(w string) bool { return strings.HasPrefix(w, "not sent yet: ") }) {
				add(ProfileUnsent, "", 0, fmt.Sprintf("Part of %q has not been sent yet.", name), "Close "+browser+" and foxsync sends it.", "")
				break
			}
		}
		if c.HeldSince != 0 && now.Sub(time.UnixMilli(c.HeldSince)) >= heldProfile {
			add(ProfileBrowserOpen, "", c.HeldSince, fmt.Sprintf("%q has waited more than a day for %s to close.", name, browser), "Close "+browser+".", "")
		}
	}
}

// word is a code of internal/diag as text.
func word(c diag.Code) string {
	b, _ := c.MarshalText()
	return string(b)
}

func whyWords(why string) string {
	switch why {
	case word(diag.CodeBlocked):
		return "an antivirus program blocked or removed a file"
	case word(diag.CodeOffline), word(diag.CodeTimeout):
		return "the server could not be reached"
	case word(diag.CodeServerError):
		return "the server had a fault"
	case word(diag.CodeDiskFull):
		return "the disk is full"
	case word(diag.CodeNoPermission):
		return "a file may not be written"
	case word(diag.CodeBadDownload):
		return "the download was damaged"
	case word(diag.CodeFileMissing), word(diag.CodeProgramMissing):
		return "a file is missing"
	}
	return "an unexpected error"
}

// ---- what is costly to find out, remembered ----

var versionRE = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?`)

var cache struct {
	sync.Mutex
	versions        map[string]string
	autoAt          time.Time
	autoKey         string
	autoOn, autoOff string
}

// versionOf asks a program its version, once per file as it is (size and time).
func versionOf(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	key := fmt.Sprintf("%s|%d|%d", path, fi.Size(), fi.ModTime().UnixNano())
	cache.Lock()
	defer cache.Unlock()
	if v, ok := cache.versions[key]; ok {
		return v
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version")
	platform.NoWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	v := versionRE.FindString(string(out))
	if cache.versions == nil {
		cache.versions = map[string]string{}
	}
	cache.versions[key] = v
	return v
}

// cachedAutostart: on Windows the answer takes a program run, so it is kept for some minutes.
func cachedAutostart(st *state.State, goos string) (on, off string) {
	query := func() (string, string) { return service.AutostartState(st.Env, goos, service.QueryTask) }
	if goos != "windows" || service.InstalledMethod(st.Env) == service.Startup { // the registry is read at once
		return query()
	}
	cache.Lock()
	defer cache.Unlock()
	if cache.autoKey != st.Env.DataDir || time.Since(cache.autoAt) > 10*time.Minute {
		cache.autoOn, cache.autoOff = query()
		cache.autoKey, cache.autoAt = st.Env.DataDir, time.Now()
	}
	return cache.autoOn, cache.autoOff
}

func forget() {
	cache.Lock()
	cache.autoKey, cache.versions = "", nil
	cache.Unlock()
}
