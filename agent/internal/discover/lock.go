package discover

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"

	"foxsync/internal/platform"
)

var (
	lockDirMu sync.Mutex
	lockDir   string
	lockPin   bool
)

// SetLockDir sets where the per-root lock files live (foxsync's private data dir). Empty means no
// cross-process locking (unit tests).
func SetLockDir(d string) {
	lockDirMu.Lock()
	defer lockDirMu.Unlock()
	if !lockPin {
		lockDir = d
	}
}

// PinLockDir fixes the folder for the rest of the process. For tests that open many data folders side by side: without
// it one test puts its lock file into the folder another test is just removing.
func PinLockDir(d string) {
	lockDirMu.Lock()
	defer lockDirMu.Unlock()
	lockDir, lockPin = d, true
}

func getLockDir() string {
	lockDirMu.Lock()
	defer lockDirMu.Unlock()
	return lockDir
}

// lockRoot serialises every foxsync process (daemon, CLI, GUI) that edits profiles.ini or the Profile
// Groups store of one browser profile root. It blocks until the lock is free. The exported mutators
// take it once at the top; the unexported variants never take it, so they can call each other.
func lockRoot(root string) func() {
	dir := getLockDir()
	if dir == "" {
		return func() {}
	}
	h := sha256.Sum256([]byte(filepath.Clean(root)))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return func() {}
	}
	f, err := os.OpenFile(filepath.Join(dir, "profiles-"+hex.EncodeToString(h[:8])+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}
	}
	if err := platform.LockFile(f, true); err != nil {
		f.Close()
		return func() {}
	}
	return func() { platform.UnlockFile(f); f.Close() }
}

// RegisterProfile: see registerProfile. Runs under the root's lock.
func RegisterProfile(root, name, relPath string) (int, error) {
	defer lockRoot(root)()
	return registerProfile(root, name, relPath)
}

// UnregisterProfile: see unregisterProfile. Runs under the root's lock.
func UnregisterProfile(root, dir, stamp string) (string, error) {
	defer lockRoot(root)()
	return unregisterProfile(root, dir, stamp)
}

// AddToStore: see addToStore. Runs under the root's lock.
func AddToStore(root, name, relPath, stamp string) (string, error) {
	defer lockRoot(root)()
	bak, err := addToStore(root, name, relPath, stamp)
	if err == nil {
		_, _ = ensureAnchor(root, stamp+"-anchor") // a new member of a store nothing points at yet (DESIGN section 41)
	}
	return bak, err
}

// RegisterNew: see registerNew. Runs under the root's lock.
func RegisterNew(root, name, relPath, stamp string) error {
	defer lockRoot(root)()
	if err := registerNew(root, name, relPath, stamp); err != nil {
		return err
	}
	// a store member is listed in no profiles.ini section, so a store whose pointer is gone (a wiped browser folder,
	// old profiles deleted by hand) would hide it: make sure the pointer and the install default are there now,
	// not only at the daemon's next 10-minute check (DESIGN section 41)
	_, _ = ensureAnchor(root, stamp+"-anchor")
	return nil
}

// RemoveFromStore: see removeFromStore. Runs under the root's lock.
func RemoveFromStore(root, dir, stamp string) (string, error) {
	defer lockRoot(root)()
	return removeFromStore(root, dir, stamp)
}

// AddToSwitcher: see addToSwitcher. Runs under the root's lock.
func AddToSwitcher(root, dir, stamp string) (*SwitcherResult, error) {
	defer lockRoot(root)()
	res, err := addToSwitcher(root, dir, stamp)
	if err == nil {
		_, _ = ensureAnchor(root, stamp+"-anchor")
	}
	return res, err
}
