package main

// The computer-wide starter looking after the person's own copy (DESIGN section 102): after a repair of the installer
// (`foxsync repair` run on the starter), and from the Start menu when that copy is broken or older than the starter.
// Only the copy of the account that runs this is ever looked at.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/health"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
	"foxsync/internal/release"
	"foxsync/internal/setup"
	"foxsync/internal/state"
)

var installedVersion = release.InstalledVersion

// ownFiles is what is in the person's folder.
type ownFiles struct {
	there   bool   // at least one of the two programs
	broken  string // what is wrong with it ("" nothing that can be seen from here)
	version string // the newest version one of its programs answers with ("" neither runs)
	older   bool   // than the starter
}

func lookAtOwn(dir, starterVersion string) (c ownFiles) {
	var versions []string
	missing := 0
	for _, name := range []string{"foxsync.exe", platform.GUIName} {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err != nil {
			missing++
			continue
		}
		c.there = true
		versions = append(versions, installedVersion(p))
	}
	for _, v := range versions {
		if v == "" {
			continue
		}
		if d, err := release.Compare(v, c.version); c.version == "" || err == nil && d > 0 {
			c.version = v
		}
	}
	switch {
	case !c.there:
	case missing > 0:
		c.broken = "A part of your foxsync is missing. Antivirus software may have removed it."
	case versions[0] == "" || versions[1] == "":
		c.broken = "A part of your foxsync does not start. It may be damaged or blocked."
	case versions[0] != versions[1]:
		c.broken = "The two programs of your foxsync are of different versions."
	}
	d, err := release.Compare(starterVersion, c.version)
	c.older = c.version != "" && err == nil && d > 0
	return c
}

// starterStep is what a starter does before it hands over.
type starterStep int

const (
	handOverNow  starterStep = iota
	setupWindow              // the setup window: it installs, or repairs by installing again
	repairWindow             // health.Repair on the person's copy
	updateWindow             // the person's copy asks its server for the update
)

// starterDecides: args are what the starter was started with; connected, that the person's copy is set up with a server;
// asked, the version of a starter that the copy was already updated for.
func starterDecides(args []string, c ownFiles, connected bool, asked, starterVersion string) starterStep {
	repair := len(args) == 1 && args[0] == "repair"
	menu := len(args) == 0 || len(args) == 1 && args[0] == "gui"
	switch {
	case !repair && !menu:
		return handOverNow
	case !c.there:
		if repair {
			return setupWindow
		}
		return handOverNow // the usual way of somebody without a copy
	case repair || c.broken != "":
		if !connected || c.version == "" {
			return setupWindow
		}
		return repairWindow
	case c.older && connected && asked != starterVersion:
		return updateWindow
	}
	return handOverNow
}

const updatedForFile = "starter.updated"

// starterFirst runs before the handover; done means the program ends with code.
func starterFirst(args []string, goos string) (code int, done bool) {
	if goos != "windows" {
		return linuxStarterRepair(args)
	}
	if !platform.Starter(exePath) {
		return 0, false
	}
	if len(args) > 1 || len(args) == 1 && args[0] != "gui" && args[0] != "repair" {
		return 0, false
	}
	env, err := paths.Resolve()
	if err != nil {
		return 0, false
	}
	dir := installDir(env)
	c := lookAtOwn(dir, version)
	if !c.there && !(len(args) == 1 && args[0] == "repair") {
		return 0, false
	}
	st, err := state.Open()
	if err != nil {
		return 0, false
	}
	cfg, err := st.LoadConfig()
	if err != nil {
		return 0, false
	}
	stamp := filepath.Join(st.Env.DataDir, updatedForFile)
	asked, _ := os.ReadFile(stamp)
	ctx := context.Background()
	exe := filepath.Join(dir, "foxsync.exe")
	open := func() error { return setupStart(platform.BackgroundExe(exe), "gui") }
	w := setup.Window{Address: setup.Shown(setup.Origin(cfg.Server)), Open: true, Auto: true}
	var a setup.Actions
	switch starterDecides(args, c, cfg.DeviceID != "", string(asked), version) {
	case handOverNow:
		return 0, false
	case setupWindow:
		err = showWindow(ctx, st, "")
	case repairWindow:
		w.Heading, w.Note, w.Install = "Checking your foxsync", c.broken, "Repair"
		a = setup.Actions{Open: open, Install: func(ctx context.Context, _ string, log func(string)) error {
			return repairOwn(ctx, st, exe, c.version, log)
		}}
		err = showSetup(w, a)
	case updateWindow:
		w.Heading, w.Install = "Updating your foxsync", "Update"
		w.Note = fmt.Sprintf("The foxsync of this computer is %s, yours is %s. Yours now asks your server for its update.", version, c.version)
		a = setup.Actions{Open: open, Install: func(ctx context.Context, _ string, log func(string)) error {
			err := updateOwn(exe, c.version, log)
			var said setup.Notice
			if errors.As(err, &said) { // it answered: not asked again for this starter
				_ = os.WriteFile(stamp, []byte(version), 0o600)
			}
			return err
		}}
		err = showSetup(w, a)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "foxsync:", err)
		return 1, true
	}
	return 0, true
}

// repairOwn is health.Repair for the copy exe of version v, with its outcome in words for the window.
func repairOwn(ctx context.Context, st *state.State, exe, v string, log func(string)) error {
	restoreChannel(st)
	var done []string
	rep, err := health.Repair(ctx, health.Env{St: st, Exe: exe, Version: v}, func(l string) {
		done = append(done, l)
		log(l)
	})
	return repairSaid(rep, done, err)
}

func repairSaid(rep health.Report, done []string, err error) error {
	if rep.Level == "" && err != nil {
		return err
	}
	var words []string
	switch rep.Level {
	case health.OK:
		words = append(words, "Your foxsync works.")
		if len(done) > 0 {
			words = append(words, "Done: "+strings.Join(done, "; ")+".")
		}
	case health.Broken:
		words = append(words, "Your foxsync is still BROKEN.")
	default:
		words = append(words, "Your foxsync needs attention.")
	}
	if len(rep.Problems) > 0 {
		words = append(words, rep.Problems[0].Text+" "+rep.Problems[0].Fix)
	}
	if err != nil {
		words = append(words, err.Error())
	}
	text := strings.Join(words, " ")
	if err != nil || rep.Level == health.Broken {
		return errors.New(text) // the button stays, to try again
	}
	return setup.Notice(text)
}

var runUpdate = func(exe string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "update")
	platform.NoWindow(cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// updateOwn lets the person's copy update itself, with its own rules for the server's target and the signature.
func updateOwn(exe, before string, log func(string)) error {
	log("Asking your server for the update…")
	out, err := runUpdate(exe)
	if after := installedVersion(exe); after != "" && after != before {
		return setup.Notice("Your foxsync was updated to " + after + ".")
	}
	if err != nil {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		return fmt.Errorf("the update did not work: %s", strings.TrimPrefix(lines[len(lines)-1], "foxsync: "))
	}
	return setup.Notice("Your server has no newer version for this computer than " + before + " yet. foxsync updates by itself when it does.")
}
