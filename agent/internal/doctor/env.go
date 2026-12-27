package doctor

import (
	"crypto/ed25519"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"foxsync/internal/discover"
	"foxsync/internal/launch"
	"foxsync/internal/platform"
	"foxsync/internal/policy"
	"foxsync/internal/release"
	"foxsync/internal/service"
	"foxsync/internal/setup"
	"foxsync/internal/state"
)

// Binary is one foxsync program found on PATH.
type Binary struct {
	Path    string // as found on PATH
	Real    string // after resolving links (two names for one file count once)
	Version string // "" when it could not be asked
}

// Env is everything a run needs from the machine. Every piece that touches the system outside the state folder can be
// replaced, so the tests describe a computer without owning one. fill sets the defaults of the empty ones.
type Env struct {
	St      *state.State
	Version string
	GOOS    string
	GOARCH  string
	Exe     string // the running program
	Now     func() time.Time

	// HTTP is the client for the unauthenticated look at the server (reachability, policy, update manifest).
	HTTP *http.Client
	// CallTimeout bounds every request to the server.
	CallTimeout time.Duration
	// LoginLockWait is how long the login check waits for the refresh lock another foxsync program holds (default 5 s).
	LoginLockWait time.Duration

	// PathBinaries lists the foxsync programs found on PATH (the running one included, when it is on PATH).
	PathBinaries func() []Binary
	// Installed says which browsers are installed (browser id -> true).
	Installed func() map[string]bool
	// InUse says whether a browser has the profile folder open.
	InUse func(dir string) (bool, string)
	// ProbeLock says whether a lock file in the data folder is held, without taking it.
	ProbeLock func(name string) platform.LockState
	// LockHolder is the program that holds a lock file of the data folder (ok false: nobody, or this system cannot tell).
	LockHolder func(name string) (exe string, ok bool)
	// Processes lists the foxsync programs of this user (Windows only).
	Processes func() ([]Proc, error)
	// VersionOf asks another foxsync program its version ("" = it could not be asked).
	VersionOf func(exe string) string
	// BootTime is when the computer was started (zero: not known).
	BootTime func() time.Time
	// Autostart names the entry that starts the background sync at login: on is one that is switched on, off describes
	// one that is there and switched off; both "" = none.
	Autostart func() (on, off string)
	// OptedOut says the owner removed the autostart entry on purpose.
	OptedOut func() bool
	// ReleaseKey is the key update manifests and the policy must be signed with.
	ReleaseKey func() (ed25519.PublicKey, error)
	// SaveRetry is how long a failing save of the rotated login token is retried (default 5 s).
	SaveRetry time.Duration
	// ExchangeAttempt bounds one try of the sign-in (default 20 s).
	ExchangeAttempt time.Duration
	// RetryPause is the wait before the sign-in is sent again (default 4 s).
	RetryPause time.Duration
	// CompareTimeout bounds the comparison of one profile folder (default 60 s).
	CompareTimeout time.Duration
	// Progress receives a line before each comparison, which can take a while (nil: silent).
	Progress io.Writer
	// TempDir is where the temporary copies go ("" = the system's).
	TempDir string
	// FreeSpace is the room left for a user in the file system of dir (ok false: not known).
	FreeSpace func(dir string) (free int64, ok bool)
	// EmbeddedPolicyVersion is the version of the policy built into this program.
	EmbeddedPolicyVersion func() int
	// PolicyServer and InstallerServer are the addresses an administrator or the computer's installer set, as written.
	PolicyServer    func() string
	InstallerServer func() string
}

func (e *Env) fill() {
	if e.GOOS == "" {
		e.GOOS = runtime.GOOS
	}
	if e.GOARCH == "" {
		e.GOARCH = runtime.GOARCH
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	if e.Exe == "" {
		if p, err := os.Executable(); err == nil {
			e.Exe = p
		}
	}
	if e.PolicyServer == nil {
		e.PolicyServer = setup.PolicyServer
	}
	if e.InstallerServer == nil {
		e.InstallerServer = setup.InstallerServer
	}
	if e.FreeSpace == nil {
		e.FreeSpace = freeSpace
	}
	if e.CompareTimeout <= 0 {
		e.CompareTimeout = 60 * time.Second
	}
	if e.CallTimeout <= 0 {
		e.CallTimeout = 20 * time.Second
	}
	if e.LoginLockWait <= 0 {
		e.LoginLockWait = 5 * time.Second
	}
	if e.HTTP == nil {
		e.HTTP = &http.Client{Timeout: e.CallTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if e.PathBinaries == nil {
		e.PathBinaries = func() []Binary { return findOnPath(e.GOOS) }
	}
	if e.Installed == nil {
		e.Installed = func() map[string]bool {
			cfg, _ := e.St.LoadConfig()
			var browsers map[string][]string
			if cfg != nil {
				browsers = cfg.Browsers
			}
			out := map[string]bool{}
			for _, b := range append([]string{discover.Firefox, discover.Waterfox}, discover.ChromiumBrowsers...) {
				if launch.Installed(b, browsers, flatpakAppDirs()) { // runs no program: `flatpak info` writes into the home folder
					out[b] = true
				}
			}
			return out
		}
	}
	if e.InUse == nil {
		e.InUse = discover.InUse
	}
	if e.ProbeLock == nil {
		e.ProbeLock = func(name string) platform.LockState { return platform.ProbeLock(filepath.Join(e.St.Env.DataDir, name)) }
	}
	if e.Processes == nil {
		e.Processes = listFoxsync
	}
	if e.GOOS == "windows" { // the lock alone does not say on Windows
		probe := e.ProbeLock
		e.ProbeLock = func(name string) platform.LockState {
			s := probe(name)
			if s == platform.LockUnknown && name == "daemon.lock" {
				return windowsDaemon(e.St, e.Processes, os.Getpid())
			}
			return s
		}
	}
	if e.LockHolder == nil {
		e.LockHolder = func(name string) (string, bool) {
			pid, ok := platform.LockHolderPID(filepath.Join(e.St.Env.DataDir, name))
			if !ok {
				return "", false
			}
			exe, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
			return exe, err == nil
		}
	}
	if e.VersionOf == nil {
		e.VersionOf = askVersion
	}
	if e.BootTime == nil {
		e.BootTime = bootTime
	}
	if e.SaveRetry <= 0 {
		e.SaveRetry = 5 * time.Second
	}
	if e.Autostart == nil {
		e.Autostart = func() (string, string) { return autostartState(e.St.Env, e.GOOS, service.QueryTask) }
	}
	if e.OptedOut == nil {
		e.OptedOut = func() bool { return service.OptOut(e.St.Env, "service") }
	}
	if e.ReleaseKey == nil {
		e.ReleaseKey = release.EmbeddedKey
	}
	if e.EmbeddedPolicyVersion == nil {
		e.EmbeddedPolicyVersion = func() int { return policy.Embedded().Version }
	}
}

// flatpakAppDirs are the folders where the system's and the user's Flatpak apps are installed.
func flatpakAppDirs() []string {
	dirs := []string{"/var/lib/flatpak/app"}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		if home, err := os.UserHomeDir(); err == nil {
			data = filepath.Join(home, ".local", "share")
		}
	}
	if data != "" {
		dirs = append(dirs, filepath.Join(data, "flatpak", "app"))
	}
	return dirs
}
