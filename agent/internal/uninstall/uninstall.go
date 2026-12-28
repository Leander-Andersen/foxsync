// Package uninstall removes foxsync from this computer (DESIGN section 89): the background sync, the tray, everything
// that starts them, the menu entries and the program files. Browser profiles are never touched. The settings, keys and
// linked profiles stay unless Forget is set, so a new install goes on where this one stopped.
package uninstall

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/desktop"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
	"foxsync/internal/release"
	"foxsync/internal/service"
	"foxsync/internal/state"
	"foxsync/internal/tray"
)

type Options struct {
	Exe string // the running program
	// Forget also removes this computer from the account and deletes foxsync's own folders (settings, keys, backups, trash).
	Forget bool
	DryRun bool
	// StopPage ends the local page server when it is another process (nil = nothing to end).
	StopPage func()
	// OwnLog is the file this process writes to and deletes itself when it ends (the local page server on Windows).
	OwnLog string
	Log    func(string)
}

// Result: Notes are the things the owner has to know or do; the uninstall itself went through.
type Result struct {
	Done  []string `json:"done"`
	Notes []string `json:"notes"`
}

var trayWait = 20 * time.Second

// Run removes foxsync. An error means that it stopped before any program file was removed; it can simply be run again.
func Run(ctx context.Context, st *state.State, o Options) (*Result, error) {
	r := &Result{Done: []string{}, Notes: []string{}}
	done := func(lines ...string) {
		for _, l := range lines {
			r.Done = append(r.Done, l)
			if o.Log != nil {
				o.Log(l)
			}
		}
	}
	note := func(f string, a ...any) { r.Notes = append(r.Notes, fmt.Sprintf(f, a...)) }
	if st.AnyStoreInstall() { // removing their files would make the browser remove the extensions
		note("Extensions that were installed from the store stay in your browsers.")
	}
	if o.Exe == "" || !filepath.IsAbs(o.Exe) {
		return r, errors.New("the path of the foxsync program is not known")
	}
	exe := platform.ConsoleExeFor(o.Exe)

	// marked first, so nothing that still runs puts an entry back meanwhile; a new install clears the marks
	hadService, hadDesktop := service.OptOut(st.Env, "service"), service.OptOut(st.Env, "desktop")
	if !o.DryRun {
		for _, k := range []string{"service", "desktop"} {
			if err := service.SetOptOut(st.Env, k, true); err != nil {
				return r, err
			}
		}
	}
	undo := func() {
		if !o.DryRun {
			_ = service.SetOptOut(st.Env, "service", hadService)
			_ = service.SetOptOut(st.Env, "desktop", hadDesktop)
		}
	}
	if !o.DryRun {
		if left, err := tray.StopRunning(st, trayWait); err != nil {
			note("The tray icon did not close (%v). It disappears when you sign out.", err)
		} else if left {
			done("closed the tray icon")
		}
	}
	d, err := service.Uninstall(st.Env, service.Options{DryRun: o.DryRun})
	done(d...)
	if err == nil && !o.DryRun {
		var stopped bool
		if stopped, err = service.StopBackground(st.Env, o.Exe); stopped {
			done("stopped the background sync")
		}
	}
	if err != nil {
		undo()
		return r, err
	}
	if o.StopPage != nil && !o.DryRun {
		o.StopPage()
	}
	if o.Forget {
		leave(ctx, st, o.DryRun, done, note)
	}
	if d, err = desktop.Remove(st.Env, o.DryRun); err != nil {
		note("Not all menu entries could be removed: %v", err)
	}
	done(d...)
	if platform.FromMSI(exe) {
		// Windows Installer put the program there and keeps count of it: it is removed there, not behind its back
		note("To take the program off too: Windows Settings, Apps, foxsync, Uninstall.")
	} else {
		if d, err = desktop.RemoveInstall(st.Env, exe, o.DryRun); err != nil {
			note("Not everything the installer registered could be removed: %v", err)
		}
		done(d...)
		removeProgram(st.Env, exe, o.DryRun, done, note)
	}
	if o.Forget {
		removeData(st.Env, o.OwnLog, o.DryRun, done, note)
	}
	return r, nil
}

// leave removes this computer from the account. The rest goes on when the server cannot be reached: a computer must be
// able to get rid of foxsync without it.
func leave(ctx context.Context, st *state.State, dry bool, done func(...string), note func(string, ...any)) {
	cfg, err := st.LoadConfig()
	if err != nil || cfg.DeviceID == "" || cfg.Server == "" {
		return // never connected
	}
	if dry {
		done("would remove this computer from the account")
		return
	}
	base, err := api.ParseServer(cfg.Server)
	if err == nil {
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		err = api.New(base, st.RefreshStore()).Leave(c)
	}
	if err != nil && !api.IsRejected(err) {
		note("This computer could not be removed from the account (%v). Remove %q yourself on %s under Computers.", err, cfg.DeviceName, cfg.Server)
		return
	}
	done("removed this computer from the account")
}

// removeProgram deletes the program files next to exe: foxsync, foxsyncw on Windows, and what updates left beside them.
func removeProgram(env paths.Env, exe string, dry bool, done func(...string), note func(string, ...any)) {
	dir := filepath.Dir(exe)
	base := strings.ToLower(filepath.Base(exe))
	if base != "foxsync" && base != "foxsync.exe" {
		note("The program %s was left alone: it does not have the name the installer gives it.", exe)
		return
	}
	if h := os.Getenv("FOXSYNC_HOME"); h != "" && !inside(env.Home, exe) {
		note("The program %s was left alone: it is not in %s.", exe, h)
		return
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		note("The program folder cannot be read: %v", err)
		return
	}
	for _, e := range ents {
		if e.IsDir() || !programFile(e.Name(), base) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if !dry {
			if err := removeFile(p); err != nil {
				note("%s could not be removed: %v", p, err)
				continue
			}
		}
		done("removed " + p)
	}
}

// programFile: base itself, its window-less twin, and their .prev, .old-*, .new and unfinished update files.
func programFile(name, base string) bool {
	n := strings.ToLower(name)
	if strings.HasPrefix(n, ".foxsync-update-") {
		return true
	}
	bases := []string{base}
	if strings.HasSuffix(base, ".exe") {
		bases = append(bases, platform.GUIName, "foxsync.ico", release.PairMarker)
	}
	for _, b := range bases {
		if n == b || n == b+".prev" || n == b+".new" || strings.HasPrefix(n, b+".old-") {
			return true
		}
	}
	return false
}

// removeFile deletes a program file. Windows cannot delete the file of a running program (this one), but can move it:
// it goes to the user's folder for temporary files, which Windows cleans up.
func removeFile(p string) error {
	err := os.Remove(p)
	for i := 0; err != nil && runtime.GOOS == "windows" && i < 10; i++ { // a program that just ended still holds its file for a moment
		if self, serr := os.Executable(); serr == nil && strings.EqualFold(self, p) {
			break
		}
		time.Sleep(200 * time.Millisecond)
		err = os.Remove(p)
	}
	if err == nil || os.IsNotExist(err) {
		return nil
	}
	if runtime.GOOS != "windows" {
		return err
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	if merr := os.Rename(p, filepath.Join(os.TempDir(), "foxsync-removed-"+hex.EncodeToString(b)+".tmp")); merr != nil {
		return err
	}
	return nil
}

func inside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// removeData deletes foxsync's own two folders.
func removeData(env paths.Env, ownLog string, dry bool, done func(...string), note func(string, ...any)) {
	for _, d := range []string{env.DataDir, env.ConfigDir} {
		if _, err := os.Lstat(d); err != nil {
			continue
		}
		if !dry {
			if err := RemoveOwnDir(d); err != nil && !onlyLeft(d, ownLog) {
				note("Some files in %s could not be removed: %v", d, err)
				continue
			}
		}
		done("removed " + d)
	}
}

// onlyLeft says that name is the only thing in dir.
func onlyLeft(dir, name string) bool {
	ents, err := os.ReadDir(dir)
	return err == nil && name != "" && len(ents) == 1 && ents[0].Name() == name
}

// RemoveOwnDir deletes one of foxsync's own folders. It never follows a link and only accepts the name foxsync uses.
func RemoveOwnDir(d string) error {
	fi, err := os.Lstat(d)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if filepath.Base(d) != "foxsync" || !fi.IsDir() {
		return fmt.Errorf("%s is not a folder of foxsync", d)
	}
	return os.RemoveAll(d)
}

// Leftovers removes what foxsync itself put beside an MSI's programs (updates keep the version before), so that the
// MSI's removal leaves no program file behind. The programs the MSI knows are its own to remove.
func Leftovers(exe string, dry bool) (done []string, err error) {
	dir := filepath.Dir(exe)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, e := range ents {
		n := strings.ToLower(e.Name())
		if e.IsDir() || !programFile(n, "foxsync.exe") || n == "foxsync.exe" || n == platform.GUIName || n == "foxsync.ico" {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if !dry {
			if err := removeFile(p); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		done = append(done, "removed "+p)
	}
	return done, errors.Join(errs...)
}
