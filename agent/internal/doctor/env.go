package doctor

import (
	"crypto/ed25519"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"foxsync/internal/discover"
	"foxsync/internal/launch"
	"foxsync/internal/platform"
	"foxsync/internal/policy"
	"foxsync/internal/release"
	"foxsync/internal/service"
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
	// Discover lists the browser profiles on disk.
	Discover func(home string, extra []discover.Root) ([]discover.Profile, error)
	// InUse says whether a browser has the profile folder open.
	InUse func(dir string) (bool, string)
	// ProbeLock says whether a lock file in the data folder is held, without taking it.
	ProbeLock func(name string) platform.LockState
	// Autostart names the entry that starts the background sync at login ("" = none).
	Autostart func() string
	// OptedOut says the owner removed the autostart entry on purpose.
	OptedOut func() bool
	// ReleaseKey is the key update manifests and the policy must be signed with.
	ReleaseKey func() (ed25519.PublicKey, error)
	// EmbeddedPolicyVersion is the version of the policy built into this program.
	EmbeddedPolicyVersion func() int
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
				if _, err := launch.Find(b, browsers); err == nil {
					out[b] = true
				}
			}
			return out
		}
	}
	if e.Discover == nil {
		e.Discover = discover.Discover
	}
	if e.InUse == nil {
		e.InUse = discover.InUse
	}
	if e.ProbeLock == nil {
		e.ProbeLock = func(name string) platform.LockState { return platform.ProbeLock(filepath.Join(e.St.Env.DataDir, name)) }
	}
	if e.Autostart == nil {
		e.Autostart = func() string { return service.InstalledMethod(e.St.Env) }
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
