// Command foxsync is the foxsync agent CLI.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"foxsync/internal/clipboard"
	"foxsync/internal/fsutil"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/daemon"
	"foxsync/internal/desktop"
	"foxsync/internal/diag"
	"foxsync/internal/discover"
	"foxsync/internal/engine"
	"foxsync/internal/health"
	"foxsync/internal/link"
	"foxsync/internal/localui"
	"foxsync/internal/platform"
	"foxsync/internal/release"
	"foxsync/internal/service"
	"foxsync/internal/setup"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
	"foxsync/internal/testknob"
	"foxsync/internal/textsafe"
	"foxsync/internal/tray"
	"foxsync/internal/uiassets"
	"foxsync/internal/uninstall"
)

var version = "0.2.0-dev"

const usage = `foxsync - sync Firefox / Waterfox profiles (end-to-end encrypted)

usage: foxsync <command> [flags]

  enroll --server <origin> [--name <device>] [--recovery-key <key>|-]
                                      enroll this device; the first device of an account creates its
                                      encryption key and prints the recovery key once. In a terminal, a
                                      later device is asked to paste the recovery key or to wait for another
                                      computer to share the key
  unlock --recovery-key <key>|-       install a key from its recovery key on an enrolled device
  recovery-key [--key-id <id>]        show the recovery key(s) of the encryption key(s) this device holds,
                                      primary first (treat it like a master password: store it in a password
                                      manager; anyone with it and access to your account data can read it)
  share-key [<device id> --fingerprint <XXXX-XXXX-XXXX-XXXX>]
                                      give another device of your account every key it lacks (type the
                                      fingerprint shown on that device); without an id: list devices
                                      that wait for keys. Prints the key check code of each key shared:
                                      then type it on the new device
  key confirm <code>                  trust a key the server offered this device after you compared its
                                      check code (XXXX-XXXX) with the one the sharing device shows
  key pending                         list the keys the server offered that this device does not trust yet,
                                      with their check codes
  key codes                           the check codes of the keys this device holds (compare them when
                                      sharing a key)
  install-service [--method systemd|cron|autostart|task] [--dry-run]
  uninstall-service                   also removes the application-menu entry, icons and tray autostart
  install-desktop [--dry-run]         application-menu entry "foxsync" (opens the GUI), its icons and the tray
                                      autostart entry, in your home directory
  uninstall-desktop [--dry-run]
  setup [--server <origin>] [--yes]   install foxsync for this account from a server, or repair it: the programs of the
                                      server's signed release, the background sync, the tray and the menu entry. A
                                      computer connected to another server is not changed
  uninstall [--forget] [--yes] [--dry-run]
                                      remove foxsync from this computer: background sync, tray, menu entries and the
                                      program. Browser profiles stay as they are. The settings and the encryption
                                      key stay too, for a later install; --forget also removes this computer from
                                      the account and deletes them, with foxsync's backups and trash
  hardware                            which parts of this computer could identify it (network cards, disks,
                                      firmware), as short hashes; no serial numbers are shown, nothing is sent
  profiles [--json]                   local profiles and their logical mapping
  link <local-profile> (--new <name> | --to <logical-id> [--adopt | --merge] | --unlink)
                                      a never-used profile can only follow an existing one (--to): it is filled
                                      from that synced profile (backup first, browser must be closed).
                                      A used profile joining a synced profile that already has data: --adopt
                                      replaces its files with the synced copy, --merge keeps both sides (conflicts
                                      are recorded). Neither: asked on a terminal, else adopt. Done at once, or by
                                      the background sync as soon as the browser is closed; a backup comes first.
  push [profile] [--merge]            snapshot + upload changed layers (merges when the head moved;
                                      --merge also merges a profile that was never synced)
  pull [profile]                      download the remote head (does not apply it)
  restore [profile] [--snapshot id]   apply remote state (profile must be closed)
  status [profile] [--changes]
  sync [profile | --all | --all-computers]
                                      push, then pull/apply when safe; always says what went up and what
                                      came down; without a profile every linked profile is synced.
                                      --all-computers: then also ask your other computers to sync now
  inspect <profile> [--snapshot id]   list what a snapshot contains (paths, pref names, no values)
  history [<local-profile>] [--other-browsers on|off]
                                      Chrome-family profiles: add the history of a synced profile's other
                                      browsers to each one (for all its computers; off unless switched on)
  extensions [<local-profile>] [--auto on|off]
                                      extensions from a browser's store in Chrome-family profiles: which are
                                      installed here, and whether they install themselves
  profile create --family firefox|waterfox|chromium|chrome|brave|vivaldi|edge|opera|operagx --name <name> [--root <dir>]
                                      a new, empty browser profile (registered in profiles.ini)
  profile copy <synced-profile> --family firefox|waterfox|chromium|chrome|brave|vivaldi|edge|opera|operagx --name <name> [--root <dir>]
                                      one-time, unlinked copy of a synced profile into a new local profile
  profile delete <local-profile> --yes [--name <exact name>] [--also-server] [--no-open]
                                      move a local profile's folder to foxsync's trash (never removed), take it
                                      out of the browser's list and unlink it; refused while the browser runs it.
                                      --also-server also prints (and opens, unless --no-open) the web app page
                                      where you confirm deleting the synced copy from the server
  notices [--dismiss <id>|--all]      synced profiles that were deleted on the server: this computer unlinked its
                                      local profiles and kept them; --dismiss keeps one as a normal profile (to
                                      trash it instead: foxsync profile delete <folder> --yes)
  profile register <folder> [--name <name>]
                                      list an unregistered profile folder where the browser looks (Profile Groups
                                      store when the browser has one, else profiles.ini); also what add-to-switcher does
  profile add-to-switcher <local-profile>
                                      show a profile that only profiles.ini lists in Firefox's profile switcher
                                      (store row + group id; browser must be closed; store backed up first)
  trash list                          list foxsync's trash (deleted profile folders): entry, browser, size, when
  trash restore <entry-or-name>       move a trashed profile back, list it in the browser again and, if it was
                                      synced, link it to its synced profile again (merge: nothing is lost);
                                      refused while that browser runs; never overwrites a folder
  trash purge <entry-or-name>|--all [--yes]
                                      delete trashed folders for good (only inside foxsync's trash); needs --yes
                                      or a typed yes. Same as: profile trash / profile restore-trash
  use-local <local-profile> [--yes]   make this computer's copy the current version on the server (all its layers),
                                      without merging other computers' changes; they stay in the history
  make-current <synced-profile-id> --layer common|firefox|waterfox --snapshot <id> [--yes]
                                      make an older version current again: committed as a new version, so every
                                      computer accepts and applies it (the web app cannot do this)
  conflicts [<profile>]               list what needs you and what was resolved automatically (the value kept,
                                      the other side's, and the rule), with ids
  conflicts resolve <profile> --keep current|other (--all | --all-auto | <id>...) [--yes]
                                      keep the value in use, or use the other side on every computer; either way
                                      the entry leaves the list (the replaced value stays in the history).
                                      --all: everything that needs you, --all-auto: everything resolved automatically
  conflicts rules [<kind> auto|ask]   show how real conflicts are decided per kind, or set one: auto (the rule
                                      decides, the entry is listed as resolved automatically) or ask (waits for you)
  look push <profile> [--yes]         make this computer's look (icon, theme) the look of the synced profile on
                                      every computer, whatever the other computers changed meanwhile
  settings-copy --from <profile> --to <profile>[,<profile>...] [--only layout,theme,prefs,search,containers,extensions] [--dry-run] [--yes]
  settings-copy --from <profile> --new <name> [--browser firefox|waterfox] [--only ...] [--dry-run]
                                      copy layout, theme, general settings, search engines and containers (and, with
                                      --only extensions, the add-on files) from one local profile into others or into
                                      a new one. Never bookmarks, history, logins, cookies, sessions, site data or ids.
                                      Both browsers must be closed; replaced files are saved first. --dry-run lists
                                      exactly what would change; changing existing profiles needs --yes
  variant create <logical-profile> --family firefox|waterfox|chromium|chrome|brave|vivaldi|edge|opera|operagx [--root <dir>]
                                      create the other browser's linked variant of a profile
  open <logical-profile> --browser firefox|waterfox [--dry-run]
                                      open a profile in a browser (creates the variant if needed)
  restart <profile> [--browser firefox|waterfox]
                                      close the browser that has the profile open (cleanly, tabs restored), apply
                                      what waits for it (a resolved conflict, a new look, remote changes), open again
  daemon [--interval minutes] [--poll minutes]
                                      background sync: push while the browser runs, final push and
                                      apply on exit, poll while closed, cross-browser guard
  ui [--port N] [--no-open] [--idle minutes]
                                      the profile manager GUI on 127.0.0.1 (random port, access token in the
                                      printed address); exits after 60 idle minutes
  gui [--server <origin>] [--no-open] [--copy]
                                      open the GUI (reuses a running one); on a new device it starts the
                                      first-run walkthrough, --server records the address to enrol at;
                                      --copy copies a one-time address (5 minutes) to the clipboard, to paste
                                      into another browser
  tray [--wait 45s]                   the status icon (system tray): status, open, sync now, pause/resume;
                                      exits quietly when there is no tray
  settings [--push-every N|default] [--poll-every N|default] [--paused true|false]
           [--auto-update on|off|default] [--device-auto-update account|always|never]
           [--trash-days N|off]
                                      the account's sync settings (managed in the web app too): effective upload /
                                      check intervals and where each value comes from; flags change them
  pause | resume                      stop / restart background syncing (the daemon keeps running)
  update [--check] [--allow-downgrade] [--rollback] [--server <origin>]
                                      install the version the server wants this computer to run (a signed release,
                                      verified with the key built into this binary); --check only looks. The
                                      previous binary is kept for --rollback. Never goes below the signed floor
  update-target [--channel main|beta] [--set <version> [--rollback]] [--clear] [--json]
                                      administrators: --channel sets the server channel every computer follows;
                                      shows the two channels (main = newest plain release, beta =
                                      newest release or test build) and the lock: --set locks every computer to
                                      one version, --clear removes the lock; --rollback marks an older locked
                                      version as an explicit roll back; lists the published versions and the
                                      computers by version
  devices [--json]                    the account's computers with the version each runs and when it was seen
  devices rename <id|name> <new name>  give a computer of the account another name
  doctor [--json] [--profile <profile>]
                                      is foxsync on this computer syncing correctly? Checks the installation, the
                                      server and account, the linked profiles, the sync state of every layer and the
                                      conflicts, and says what to do about each problem. Changes nothing, except that a missing
                                      or doubled menu entry is put right. Exit status:
                                      0 everything fine, 1 warnings only, 2 something is wrong
  privacy [read]                      what the server stores about you; "read" says you have read it
  export [--out <file>]               save everything the server holds about your account
  account delete                      delete your account: opens the website, where you sign in (if the server
                                      allows it; nothing is deleted from here)
  report ["what went wrong"] [--when 14:30] [--about NAME] [--no-names] [--show] [--save FILE] [--send-saved]
                                      send a problem report to the server's administrator
  diagnostics [off|errors|detailed|show]
                                      whether your account sends diagnostics (which step failed, how often; never
                                      names, paths or messages); show: the last events exactly as they were sent
  repair                              put foxsync on this computer right: missing program files (from the signed
                                      release of the same version), start at sign-in, menu entries, background sync;
                                      status says first whether anything is wrong
  version                            version and commit

exit status: 0 ok, 1 error, 2 usage, 3 conflict (remote head moved; nothing changed locally)
`

type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

func main() {
	platform.SystemDLLsOnly() // first: before anything can load a DLL
	state.RunningVersion = version
	platform.WaitForParentAtStart() // a Windows re-exec: let the old process finish exiting (and release its locks) first
	if len(os.Args) > 1 && (os.Args[1] == "daemon" || os.Args[1] == "tray") {
		platform.HideConsole() // started by Task Scheduler or the Run key on Windows: no console window to keep open
	}
	leaveOwnFolder(exePath, runtime.GOOS)                            // before a handover: the program started there would inherit the folder
	if code, done := starterFirst(os.Args[1:], runtime.GOOS); done { // a broken or older own copy of a starter
		os.Exit(code)
	}
	if code, handed := handOver(os.Args[1:]); handed {
		os.Exit(code)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	if err != nil {
		var ee *exitError
		code := 1
		if errors.As(err, &ee) {
			code = ee.code
		}
		var ce *engine.ConflictError
		if errors.As(err, &ce) {
			code = 3
		}
		if err.Error() != "" {
			fmt.Fprintln(os.Stderr, "foxsync:", textsafe.Clean(err.Error()))
		}
		os.Exit(code)
	}
}

func usageErr(f string, a ...any) error { return &exitError{2, fmt.Sprintf(f, a...)} }

// parse allows flags after positional arguments (go's flag package stops at the first one).
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, &exitError{0, ""}
			}
			return nil, usageErr("%v", err)
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func run(ctx context.Context, args []string, in io.Reader, out, errw io.Writer) error {
	// everything printed may contain names and messages from the server: no control sequences reach the terminal
	out, errw = &textsafe.Writer{W: out}, &textsafe.Writer{W: errw}
	if len(args) == 0 {
		if handled, err := noArguments(ctx, out); handled {
			return err
		}
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(out, generalUsage())
		return nil
	}
	cmd, rest := args[0], args[1:]
	if cmd == "version" || cmd == "--version" {
		fmt.Fprintln(out, versionLine())
		return nil
	}
	if cmd == "hardware" { // before state.Open: it creates nothing, also when run with sudo to compare
		return cmdHardware(rest, out)
	}
	st, err := state.Open()
	if err != nil {
		return err
	}
	snapshot.AgentVersion = version // a file index written by another version is ignored
	restoreChannel(st)
	if notInstalled(st) {
		if handled, err := onStarter(ctx, st, cmd, rest, in, out); handled {
			return err
		}
	}
	if cmd == "link" && len(rest) > 0 && link.IsLink(rest[0]) { // what a browser runs for a foxsync:// link
		return cmdLinkURL(ctx, st, rest, out)
	}
	if cmd == "doctor" { // read-only: it opens no engine (engine.Open refreshes keys, writes notes and unlinks deleted profiles)
		return cmdDoctor(ctx, st, rest, out, errw)
	}
	switch cmd {
	case "admin":
		return cmdAdmin(ctx, st, rest, out, errw)
	case "setup":
		return cmdSetup(ctx, st, rest, in, out)
	case "uninstall":
		return cmdUninstall(ctx, st, rest, in, out)
	case "update":
		return diagUpdated(st, rest, cmdUpdate(ctx, st, rest, out, errw))
	case "privacy":
		return cmdPrivacy(ctx, st, rest, out)
	case "account":
		return cmdAccount(ctx, st, rest, out)
	case "export":
		return cmdExport(ctx, st, rest, out)
	case "report":
		return cmdReport(ctx, st, rest, out)
	case "diagnostics":
		return cmdDiagnostics(ctx, st, rest, out)
	case "repair":
		return cmdRepair(ctx, st, rest, out)
	case "enroll":
		return cmdEnroll(ctx, st, rest, in, out, errw)
	case "unlock":
		fs := flag.NewFlagSet("unlock", flag.ContinueOnError)
		key := fs.String("recovery-key", "", "recovery key, or - to read it from stdin")
		if _, err := parse(fs, rest); err != nil {
			return err
		}
		k := firstNonEmpty(*key, os.Getenv("FOXSYNC_RECOVERY_KEY"))
		if k == "-" {
			line, _ := bufioLine(in)
			k = line
		}
		if k == "" {
			return usageErr("unlock needs --recovery-key")
		}
		err := engine.Unlock(ctx, st, k, engine.EnrollOpts{Out: out, Err: errw})
		// a computer that got the key only now was not asked when it was set up
		if f, ok := in.(*os.File); err == nil && ok && isTTY(f) {
			if err = privacyAsk(ctx, st, in, out); err == nil {
				err = diagAsk(ctx, st, in, out)
			}
		}
		return err
	case "recovery-key":
		return cmdRecoveryKey(ctx, st, rest, out, errw)
	case "key":
		return cmdKey(ctx, st, rest, out)
	case "install-service", "uninstall-service":
		fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
		method := fs.String("method", "", service.Methods()+" (default: first that works)")
		dry := fs.Bool("dry-run", false, "show what would be done")
		if _, err := parse(fs, rest); err != nil {
			return err
		}
		if cmd == "uninstall-service" {
			// marked first: stopping takes a moment, and the tray must not put the service back meanwhile
			had := service.OptOut(st.Env, "service")
			if !*dry {
				_ = service.SetOptOut(st.Env, "service", true)
			}
			done, err := service.Uninstall(st.Env, service.Options{DryRun: *dry})
			if err != nil && !*dry && !had {
				_ = service.SetOptOut(st.Env, "service", false)
			}
			if dd, derr := desktop.Remove(st.Env, *dry); derr == nil {
				done = append(done, dd...)
			} else if err == nil {
				err = derr
			}
			if !*dry && err == nil { // removed on purpose: foxsync must not put them back by itself
				_ = service.SetOptOut(st.Env, "desktop", true)
			}
			for _, d := range done {
				fmt.Fprintln(out, d)
			}
			if err == nil && len(done) == 0 {
				fmt.Fprintln(out, "nothing to remove")
			}
			return err
		}
		if runtime.GOOS == "windows" && *method == service.Task {
			return usageErr("foxsync no longer makes scheduled tasks; the method is " + service.Startup)
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		r, err := service.Install(st.Env, exe, service.Options{Method: *method, DryRun: *dry})
		if err != nil {
			return err
		}
		if !*dry {
			_ = service.SetOptOut(st.Env, "service", false)
		}
		fmt.Fprintf(out, "service method: %s\n", r.Method)
		for _, d := range r.Detail {
			fmt.Fprintln(out, " ", d)
		}
		return nil
	case "install-desktop", "uninstall-desktop":
		fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
		dry := fs.Bool("dry-run", false, "show what would be done")
		if _, err := parse(fs, rest); err != nil {
			return err
		}
		var done []string
		var err error
		if cmd == "uninstall-desktop" {
			done, err = desktop.Remove(st.Env, *dry)
			if err == nil && !*dry {
				_ = service.SetOptOut(st.Env, "desktop", true)
			}
			if err == nil && len(done) == 0 {
				fmt.Fprintln(out, "nothing to remove")
			}
		} else {
			var exe string
			if exe, err = os.Executable(); err == nil {
				done, err = desktop.Install(st.Env, exe, *dry)
				if err == nil && !*dry {
					_ = service.SetOptOut(st.Env, "desktop", false)
				}
			}
			if err == nil {
				for i := range done {
					if !strings.HasPrefix(done[i], desktop.NotePrefix) {
						done[i] = "wrote " + done[i]
					}
				}
			}
		}
		for _, d := range done {
			fmt.Fprintln(out, d)
		}
		return err
	case "pause", "resume":
		if err := st.SetUserPaused(cmd == "pause"); err != nil {
			return err
		}
		if cmd == "pause" {
			fmt.Fprintln(out, "background syncing is paused (foxsync sync still works); resume with: foxsync resume")
		} else {
			fmt.Fprintln(out, "background syncing resumed")
		}
		return nil
	case "gui":
		return cmdGUI(ctx, st, rest, out, errw)
	case "tray":
		return cmdTray(ctx, st, rest, errw)
	case "quit":
		return cmdQuit(st, rest...)
	case "msi-resume":
		return cmdMSIResume(st, errw)
	case "msi-remove":
		return cmdMSIRemove(st, out)
	case "welcome":
		return cmdWelcome(ctx, st, rest, out, errw)
	case "profiles":
		return cmdProfiles(st, rest, out)
	case "notices":
		return cmdNotices(st, rest, out)
	case "ui":
		return cmdUI(ctx, st, rest, out, errw)
	}

	if cmd == "daemon" {
		fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
		iv := fs.Int("interval", 0, "minutes between pushes while the browser runs (default from config, else 10)")
		poll := fs.Int("poll", 0, "minutes between remote checks (default 3)")
		tick := fs.Duration("tick", 0, "in-use polling interval (default 5s)")
		pushEvery := fs.Duration("push-every", 0, "push interval while the browser runs, e.g. 10m (overrides --interval)")
		pollEvery := fs.Duration("poll-every", 0, "remote check interval, e.g. 3m (overrides --poll)")
		if _, err := parse(fs, rest); err != nil {
			return err
		}
		return cmdDaemon(ctx, st, *iv, *poll, *tick, *pushEvery, *pollEvery, errw)
	}

	if cmd == "status" { // first, and without the server: a broken computer may not get further
		if cfg, err := st.LoadConfig(); err == nil && cfg.DeviceID != "" {
			printHealth(out, health.Check(healthEnv(st)))
		}
	}

	// everything below needs an enrolled device with a master key
	e, err := engine.Open(ctx, st, out, errw)
	if err != nil {
		return err
	}
	switch cmd {
	case "link":
		fs := flag.NewFlagSet("link", flag.ContinueOnError)
		newName := fs.String("new", "", "create a new logical profile with this name")
		to := fs.String("to", "", "link to an existing logical profile id")
		unlink := fs.Bool("unlink", false, "remove the link of this profile (directory and server data stay)")
		adopt := fs.Bool("adopt", false, "with --to: replace this profile's files with the synced copy (after a backup)")
		mergeFirst := fs.Bool("merge", false, "with --to: keep both sides; differing values are recorded as conflicts")
		pos, err := parse(fs, rest)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return usageErr("link needs exactly one local profile")
		}
		if *adopt && *mergeFirst {
			return usageErr("--adopt and --merge exclude each other")
		}
		if (*adopt || *mergeFirst) && *to == "" {
			return usageErr("--adopt and --merge only go with --to <logical-id>")
		}
		if *unlink {
			m, err := e.Unlink(pos[0])
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "stopped syncing %s (was logical profile %s %q)\n", m.Path, m.LogicalID, m.LogicalName)
			return nil
		}
		intent := ""
		switch {
		case *adopt:
			intent = state.TransferAdopt
		case *mergeFirst:
			intent = state.TransferMerge
		case *to != "":
			intent = state.TransferAdopt // no terminal: replace with the synced copy, after a backup
			if f, ok := in.(*os.File); ok && isTTY(f) && linkNeedsChoice(e, pos[0]) {
				intent = askTransfer(in, out)
			}
		}
		lr, err := e.LinkWith(ctx, pos[0], *newName, *to, intent)
		if err != nil {
			return err
		}
		m := &lr.Mapping
		printNotYet(out, m.Family)
		if j := lr.Join; j != nil {
			fmt.Fprintf(out, "linked %s (%s) -> logical profile %s %q\n", m.Path, m.Family, m.LogicalID, m.LogicalName)
			if j.HadLayer {
				fmt.Fprintf(out, "  never-used profile filled: pulled common + %s\n", m.Family)
			} else {
				fmt.Fprintf(out, "  never-used profile filled from common; %s layer started empty\n", m.Family)
			}
			if j.Variant != nil && j.Variant.Restore != nil && j.Variant.Restore.Backup != "" {
				fmt.Fprintf(out, "  backup: %s\n", j.Variant.Restore.Backup)
			}
			for _, w := range j.Variant.Warnings {
				fmt.Fprintf(out, "  warning: %s\n", w)
			}
			return nil
		}
		fmt.Fprintf(out, "linked %s (%s) -> logical profile %s %q; layers: common + %s\n", m.Path, m.Family, m.LogicalID, m.LogicalName, m.Family)
		switch {
		case lr.TransferErr != nil:
			return fmt.Errorf("linked, but the first transfer did not finish (the background sync retries; linking again continues it): %w", lr.TransferErr)
		case lr.TransferPending:
			fmt.Fprintf(out, "  the synced profile already has data; foxsync joins it by itself once the browser is closed and this computer has the profile's key (%s, backup first)\n", m.FirstTransfer)
		case lr.Transfer != nil:
			fmt.Fprintf(out, "  first transfer (%s) done; backup: %s\n", lr.Transfer.Intent, lr.Transfer.Backup)
			for _, w := range lr.Transfer.SignIn {
				fmt.Fprintf(out, "  warning: %s\n", w)
			}
		}
		return nil
	case "push", "pull", "sync", "status":
		fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
		changes := fs.Bool("changes", false, "status: also check for local changes (takes a snapshot)")
		mergeNoBase := fs.Bool("merge", false, "push/sync: also merge a profile that never synced this layer")
		all := fs.Bool("all", false, "sync: every synced profile (this is already the default without a profile argument)")
		everywhere := fs.Bool("all-computers", false, "sync: every synced profile here, then ask your other computers to sync now")
		pos, err := parse(fs, rest)
		if err != nil {
			return err
		}
		if len(pos) > 1 {
			return usageErr("at most one profile")
		}
		sel := ""
		if len(pos) == 1 {
			sel = pos[0]
		}
		if *all && sel != "" {
			return usageErr("--all and a profile name exclude each other")
		}
		if *everywhere && (cmd != "sync" || sel != "") {
			return usageErr("--all-computers is for `foxsync sync` without a profile name")
		}
		if cmd == "status" {
			if ident, err := st.DeviceIdentity(); err == nil {
				cfg, _ := st.LoadConfig()
				fmt.Fprintf(out, "computer: %s (%s)  key fingerprint: %s\n", cfg.DeviceName, cfg.DeviceID, crypt.Fingerprint(ident.Recipient().String()))
			}
			printKeyStatus(ctx, e, out, errw)
			printUsage(ctx, e, st, out)
			printUpdateState(out, st)
			printPendingUpdate(out, st)
		}
		if *mergeNoBase {
			e.Merger = &engine.ThreeWay{AllowNoBase: true, Attempts: 8, Sleep: time.Sleep}
		}
		ms, err := e.Mappings(sel)
		if err != nil {
			if cmd == "status" && sel == "" && len(st.Notices()) > 0 {
				printNotices(out, st) // everything linked here was deleted on the server
				return nil
			}
			return err
		}
		err = runOnMappings(ctx, e, cmd, ms, sel != "", *changes, out, errw)
		if *everywhere { // after the sync here, so the others get what it uploaded
			if rerr := askAllComputers(ctx, e, out); rerr != nil {
				err = errors.Join(err, rerr)
			}
		}
		printNotices(out, st)
		return err
	case "restore":
		fs := flag.NewFlagSet("restore", flag.ContinueOnError)
		snap := fs.String("snapshot", "", "snapshot id to restore (its layer only)")
		pos, err := parse(fs, rest)
		if err != nil {
			return err
		}
		if len(pos) > 1 {
			return usageErr("at most one profile")
		}
		sel := ""
		if len(pos) == 1 {
			sel = pos[0]
		} else if *snap != "" {
			return usageErr("--snapshot needs a profile")
		}
		ms, err := e.Mappings(sel)
		if err != nil {
			return err
		}
		var firstErr error
		for _, m := range ms {
			if err := e.CheckKey(ctx, m.LogicalID); err != nil {
				if de, ok := engine.IsDeleted(err); ok && sel == "" {
					fmt.Fprintf(out, "%s: skipped, %v\n", m.Path, de)
					continue
				}
				if nk, ok := engine.IsNeedKey(err); ok && sel == "" {
					fmt.Fprintf(out, "%s: skipped, %v\n", m.Path, nk)
					continue
				}
			}
			r, err := e.RestoreProfile(ctx, m, engine.RestoreOpts{Snapshot: *snap})
			if err != nil {
				fmt.Fprintf(errw, "%s: %v\n", m.Path, err)
				if firstErr == nil {
					firstErr = errors.New("")
				}
				continue
			}
			printRestore(out, m, r)
		}
		return firstErr
	case "settings":
		return cmdSettings(ctx, e, rest, out, errw)
	case "devices":
		return cmdDevices(ctx, e, rest, out)
	case "update-target":
		return cmdUpdateTarget(ctx, e, rest, out)
	case "share-key":
		fs := flag.NewFlagSet("share-key", flag.ContinueOnError)
		fp := fs.String("fingerprint", "", "the fingerprint printed on the other computer (enroll / status)")
		pos, err := parse(fs, rest)
		if err != nil {
			return err
		}
		return cmdShareKey(ctx, e, pos, *fp, out)
	case "inspect":
		fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
		snap := fs.String("snapshot", "", "snapshot id (default: remote head of each layer)")
		pos, err := parse(fs, rest)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return usageErr("inspect needs one profile")
		}
		ms, err := e.Mappings(pos[0])
		if err != nil { // also accept a logical profile name or id
			var lerr error
			if ms, lerr = e.LogicalMappings(pos[0]); lerr != nil {
				return err
			}
		}
		return e.Inspect(ctx, ms, *snap)
	case "history":
		return cmdHistory(e, rest, out)
	case "extensions":
		return cmdExtensions(e, rest, out)
	case "profile":
		return cmdProfile(ctx, e, rest, in, out)
	case "trash":
		return cmdTrash(ctx, e, rest, in, out)
	case "use-local":
		return cmdUseLocal(ctx, e, rest, in, out)
	case "make-current":
		return cmdMakeCurrent(ctx, e, rest, in, out)
	case "conflicts":
		return cmdConflicts(ctx, e, rest, in, out)
	case "look":
		return cmdLook(ctx, e, rest, in, out)
	case "settings-copy":
		return cmdSettingsCopy(ctx, e, rest, out)
	case "variant":
		if len(rest) == 0 || rest[0] != "create" {
			return usageErr("usage: foxsync variant create <logical-profile> --family firefox|waterfox|chromium|chrome|brave|vivaldi|edge|opera|operagx [--root <dir>]")
		}
		fs := flag.NewFlagSet("variant create", flag.ContinueOnError)
		fam := fs.String("family", "", "firefox, waterfox, chromium, chrome, brave, vivaldi, edge, opera or operagx")
		root := fs.String("root", "", "profile root to create the profile in (default: the family's root with a profiles.ini)")
		pos, err := parse(fs, rest[1:])
		if err != nil {
			return err
		}
		if len(pos) != 1 || *fam == "" {
			return usageErr("variant create needs one logical profile and --family")
		}
		r, err := e.CreateVariant(ctx, pos[0], *fam, *root)
		if r != nil {
			printNotYet(out, r.Mapping.Family)
			if r.Created {
				fmt.Fprintf(out, "created %s variant of %q at %s (%s)\n", r.Mapping.Family, r.Mapping.LogicalName, r.Mapping.Path, regDesc(r.Mapping.Family, r.Root))
				if r.Restore != nil {
					printRestore(out, r.Mapping, r.Restore)
				}
			} else {
				fmt.Fprintf(out, "%q already has a %s variant: %s\n", r.Mapping.LogicalName, r.Mapping.Family, r.Mapping.Path)
			}
			for _, w := range r.Warnings {
				fmt.Fprintf(out, "  warning: %s\n", w)
			}
		}
		return err
	case "restart":
		fs := flag.NewFlagSet("restart", flag.ContinueOnError)
		br := fs.String("browser", "", "only the copy in firefox or waterfox (default: every open copy)")
		extra := fs.String("browser-args", os.Getenv("FOXSYNC_BROWSER_ARGS"), "extra arguments for the browser (space separated)")
		pos, err := parse(fs, rest)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return usageErr("usage: foxsync restart <profile> [--browser firefox|waterfox]")
		}
		ms, err := e.LogicalMappings(pos[0])
		if err != nil {
			if ms, err = e.Mappings(pos[0]); err != nil {
				return err
			}
		}
		n := 0
		for _, m := range ms {
			if *br != "" && m.Family != *br {
				continue
			}
			if open, _ := discover.InUse(m.Path); !open {
				continue
			}
			r, err := e.RestartProfile(ctx, m, strings.Fields(*extra))
			if err != nil {
				return fmt.Errorf("%s: %w", m.Path, err)
			}
			n++
			fmt.Fprintf(out, "%s (%s): closed pid %d, synced, opened again as pid %d\n", r.Profile, m.Family, r.Closed, r.PID)
			if r.SyncNote != "" {
				fmt.Fprintln(out, "  note:", r.SyncNote)
			}
		}
		if n == 0 {
			return errors.New("no browser has that profile open on this computer")
		}
		return nil
	case "open":
		fs := flag.NewFlagSet("open", flag.ContinueOnError)
		br := fs.String("browser", "", "firefox, waterfox, chromium, chrome, brave, vivaldi, edge, opera or operagx")
		dry := fs.Bool("dry-run", false, "print the command instead of starting the browser")
		extra := fs.String("browser-args", os.Getenv("FOXSYNC_BROWSER_ARGS"), "extra arguments for the browser (space separated)")
		pos, err := parse(fs, rest)
		if err != nil {
			return err
		}
		if len(pos) != 1 || *br == "" {
			return usageErr("open needs one logical profile and --browser")
		}
		r, err := e.OpenProfile(ctx, pos[0], engine.OpenOpts{Family: *br, Extra: strings.Fields(*extra), DryRun: *dry})
		if r != nil {
			if r.Created != nil && r.Created.Created {
				fmt.Fprintf(out, "created %s variant at %s\n", r.Mapping.Family, r.Mapping.Path)
				for _, w := range r.Created.Warnings {
					fmt.Fprintf(out, "  warning: %s\n", w)
				}
			}
			if r.SyncNote != "" {
				fmt.Fprintln(out, "note:", r.SyncNote)
			}
			switch {
			case r.InUse:
				fmt.Fprintf(out, "%s is already running on %s\n", *br, r.Mapping.Path)
			case *dry:
				fmt.Fprintln(out, strings.Join(r.Command, " "))
			case r.PID > 0:
				fmt.Fprintf(out, "started %s (pid %d) on %s\n", *br, r.PID, r.Mapping.Path)
			}
		}
		return err
	}
	fmt.Fprint(errw, generalUsage())
	return usageErr("unknown command %q", cmd)
}

// linkNeedsChoice: a used (not empty) local profile, which is the only kind that has something to choose.
func linkNeedsChoice(e *engine.Engine, sel string) bool {
	ps, err := e.LocalProfiles()
	if err != nil {
		return false
	}
	p, err := engine.ResolveLocal(ps, sel)
	return err == nil && p.Exists && !p.Empty
}

// askTransfer asks once how a used profile joins a synced profile that has data; adopt is the default.
func askTransfer(in io.Reader, out io.Writer) string {
	fmt.Fprint(out, `If the synced profile already has data, how should this profile join it?
  [a] adopt: this profile becomes the synced copy (its own files are replaced; a backup is taken first)
  [m] merge: keep both sides (differing values are recorded as conflicts)
Choose a or m [a]: `)
	l, _ := bufioLine(in)
	if strings.HasPrefix(strings.ToLower(l), "m") {
		return state.TransferMerge
	}
	return state.TransferAdopt
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

func bufioLine(r io.Reader) (string, error) {
	var sb strings.Builder
	buf := make([]byte, 1)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if buf[0] == '\n' {
				break
			}
			sb.WriteByte(buf[0])
		}
		if err != nil {
			return strings.TrimSpace(sb.String()), err
		}
	}
	return strings.TrimSpace(sb.String()), nil
}

func isTTY(f *os.File) bool {
	return platform.IsTerminal(f)
}

func cmdEnroll(ctx context.Context, st *state.State, args []string, in io.Reader, out, errw io.Writer) error {
	fs := flag.NewFlagSet("enroll", flag.ContinueOnError)
	server := fs.String("server", "", "server origin, e.g. https://foxsync.isame12.no")
	name := fs.String("name", "", "computer name (default: hostname)")
	rk := fs.String("recovery-key", "", "recovery key of an existing account (or - to read stdin)")
	first := fs.Bool("first-device", false, "deprecated, ignored: the server tells whether the account has a key")
	force := fs.Bool("force", false, "enroll again although this machine is already enrolled")
	ifNeeded := fs.Bool("if-needed", false, "do nothing (exit 0) when this machine is already enrolled (used by the installer)")
	wait := fs.Duration("wait-key", 0, "how long to wait for another computer to wrap the master key (default 10m)")
	poll := fs.Duration("poll-interval", 0, "override the poll interval (testing)")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	cur, cerr := st.LoadConfig()
	if *server == "" && cerr == nil {
		*server = cur.Server
	}
	if *server == "" {
		return usageErr("enroll needs --server <origin>")
	}
	f, _ := in.(*os.File)
	terminal := f != nil && isTTY(f)
	if cerr == nil && cur.DeviceID != "" && !*force {
		done, again, err := enrolledAlready(ctx, st, cur, *server, *ifNeeded, terminal, in, out)
		if done || err != nil {
			return err
		}
		if again {
			*force = true
			if *name == "" {
				*name = cur.DeviceName
			}
		}
	}
	key := firstNonEmpty(*rk, os.Getenv("FOXSYNC_RECOVERY_KEY"))
	if *first {
		fmt.Fprintln(errw, "note: --first-device is ignored; the server tells whether the account already has a key")
	}
	err := engine.Enroll(ctx, st, engine.EnrollOpts{
		Server: *server, Name: *name, RecoveryKey: key, FirstDevice: *first, Force: *force,
		WaitKey: *wait, PollEvery: *poll, In: in, Out: out, Err: errw,
		Interactive: terminal, After: &in,
	})
	if err == nil && terminal {
		if err = privacyAsk(ctx, st, in, out); err == nil {
			err = diagAsk(ctx, st, in, out)
		}
	}
	return err
}

// enrolledAlready decides what `foxsync enroll` does on a computer that is set up: nothing (done), a new approval
// (again), or go on to the usual refusal. A new approval never sends the stored login to another address.
func enrolledAlready(ctx context.Context, st *state.State, cur *state.Config, server string, ifNeeded, terminal bool, in io.Reader, out io.Writer) (done, again bool, err error) {
	base, perr := api.ParseServer(server)
	if perr != nil {
		return false, false, engine.AddressError(server)
	}
	ask := func(q string) string {
		fmt.Fprint(out, q)
		// byte by byte: what follows stays for the key prompt, which needs the terminal itself to hide the key
		var l []byte
		for b := make([]byte, 1); len(l) < 100; {
			if n, err := in.Read(b); n == 0 || err != nil || b[0] == '\n' {
				break
			}
			l = append(l, b[0])
		}
		return strings.ToLower(strings.TrimSpace(string(l)))
	}
	if base.String() != cur.Server {
		fmt.Fprintf(out, "This computer is set up with %s, not %s.\n", cur.Server, base.String())
		if terminal && ask("Move it to the new address? It is approved there like a new computer; profiles and keys stay. [y/N] ") == "y" {
			return false, true, nil
		}
		fmt.Fprintf(out, "The address was not changed. To change it, run: foxsync enroll --server %s\n", base.String())
		return true, false, nil
	}
	// a revoked computer is connected again without --force; its profiles and keys stay
	if rejected, err := engine.LoginRejected(ctx, st); err == nil && rejected {
		fmt.Fprintln(out, "The server no longer accepts this computer (it was removed), so it is connected again. Its profiles and keys stay.")
		return false, true, nil
	}
	if cur.AccountCheck {
		var other *engine.OtherAccountError
		switch err := engine.CheckAccount(ctx, st); {
		case err == nil:
		case !errors.As(err, &other):
			return false, false, err
		default:
			fmt.Fprintln(out, other.Error())
			if !terminal {
				return false, false, errors.New("nothing was changed; run foxsync enroll in a terminal to choose")
			}
			switch ask("\n  [1] Connect again, and approve it in the right account\n  [2] Go on with the account \"" + other.Account + "\": the profiles of the other account stop syncing here; browser data stays\nType 1 or 2 (anything else leaves it as it is): ") {
			case "1":
				return false, true, nil
			case "2":
				if err := engine.UseThisAccount(ctx, st); err != nil {
					return false, false, err
				}
				if err := engine.SetUpKeys(ctx, st, engine.EnrollOpts{In: in, Out: out, Err: out, Interactive: true}); err != nil {
					return false, false, err
				}
				fmt.Fprintln(out, "Done. Link your profiles with: foxsync link")
				return true, false, nil
			}
			return true, false, nil
		}
	}
	if ifNeeded {
		fmt.Fprintf(out, "This computer is already connected as computer %s.\n", cur.DeviceID)
		return true, false, nil
	}
	return false, false, nil
}

// cmdKey handles `foxsync key confirm|pending|codes`. None of them needs a working key, so none opens the engine.
func cmdKey(ctx context.Context, st *state.State, args []string, out io.Writer) error {
	if len(args) == 0 {
		return usageErr("usage: foxsync key confirm <code> | pending | codes")
	}
	switch args[0] {
	case "confirm":
		if len(args) != 2 {
			return usageErr("usage: foxsync key confirm <code>   (the check code, like AB3D-7KQ2, shown on the computer that shared the key)")
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		ids, err := engine.ConfirmKeyOnDevice(cctx, st, args[1])
		if err != nil {
			return err
		}
		for _, id := range ids {
			fmt.Fprintf(out, "key %s confirmed: this computer trusts it now\n", id)
		}
		return nil
	case "pending":
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		p, err := engine.OfferedKeys(cctx, st)
		if err != nil {
			return err
		}
		if len(p) == 0 {
			fmt.Fprintln(out, "the server offers this computer no key that needs confirming")
			return nil
		}
		fmt.Fprint(out, engine.DescribePending(p))
		return nil
	case "codes":
		ring, err := st.Keyring()
		if err != nil {
			return err
		}
		ids := st.KeyIDs()
		if len(ids) == 0 {
			fmt.Fprintln(out, "this computer holds no key")
		}
		for _, id := range ids {
			c, err := crypt.KeyCheckCode(id, ring[id])
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "key %s   check code %s\n", id, c)
		}
		return nil
	}
	return usageErr("usage: foxsync key confirm <code> | pending | codes")
}

// cmdRecoveryKey prints the recovery key of every key in this device's keyring, re-derived the way the
// enroll / setup flow does. The account's primary key comes from the server when it answers.
func cmdRecoveryKey(ctx context.Context, st *state.State, args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("recovery-key", flag.ContinueOnError)
	only := fs.String("key-id", "", "show only the key with this id")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	primary := ""
	if cfg, err := st.LoadConfig(); err == nil && cfg.Server != "" && cfg.DeviceID != "" {
		if base, err := api.ParseServer(cfg.Server); err == nil {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if me, err := api.New(base, st.RefreshStore()).Me(cctx); err == nil && me.Account.PrimaryKeyID != nil {
				primary = *me.Account.PrimaryKeyID
			}
			cancel()
		}
	}
	keys, err := engine.RecoveryKeys(st, primary, *only)
	if err != nil {
		return err
	}
	fmt.Fprintln(errw, "Treat a recovery key like a master password: store it in a password manager. Anyone with it and access to your account data can read your profiles.")
	for _, k := range keys {
		label := "key"
		if k.Primary {
			label = "primary key"
		}
		fmt.Fprintf(out, "\n%s %s\n%s\n", label, k.KeyID, k.Key)
	}
	return nil
}

func cmdProfiles(st *state.State, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("profiles", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "machine readable output")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	cfg, err := st.LoadConfig()
	if err != nil {
		return err
	}
	ps, err := discover.Discover(st.Env.Home, cfg.ExtraRoots)
	if err != nil {
		return err
	}
	type row struct {
		discover.Profile
		InUse       bool   `json:"in_use"`
		InUseWhy    string `json:"in_use_why,omitempty"`
		LogicalID   string `json:"logical_id,omitempty"`
		LogicalName string `json:"logical_name,omitempty"`
	}
	var rows []row
	for _, p := range ps {
		r := row{Profile: p}
		if p.Exists {
			r.InUse, r.InUseWhy = discover.InUse(p.Path)
		}
		if m := cfg.Mapping(p.Path); m != nil {
			r.LogicalID, r.LogicalName = m.LogicalID, m.LogicalName
		}
		rows = append(rows, r)
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "no browser profiles found (Firefox, Waterfox, Chromium, Chrome, Brave, Vivaldi, Edge, Opera, Opera GX)")
		printUnreadable(out, st.Env.Home, cfg.ExtraRoots)
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "FAMILY\tNAME\tGROUP\tDEFAULT\tIN-USE\tLOGICAL\tPATH")
	for _, r := range rows {
		logical := "-"
		if r.LogicalID != "" {
			logical = r.LogicalName + " (" + r.LogicalID + ")"
		}
		path := r.Path
		if !r.Exists {
			path += " (missing)"
		}
		group := r.Group
		if group == "" {
			group = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Family, r.Name, group, yn(r.Default), yn(r.InUse), logical, path)
	}
	err = tw.Flush()
	printUnreadable(out, st.Env.Home, cfg.ExtraRoots)
	return err
}

func yn(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// askAllComputers is `foxsync sync --all-computers`: the web app's "Ask my computers to sync" from the command line.
func askAllComputers(ctx context.Context, e *engine.Engine, out io.Writer) error {
	at, err := e.API.RequestSync(ctx)
	var ae *api.APIError
	switch {
	case errors.As(err, &ae) && ae.Status == 429:
		fmt.Fprintln(out, "your other computers were asked to sync a moment ago; try again in 20 seconds")
		return nil
	case errors.As(err, &ae) && ae.Status == 404:
		return errors.New("this server cannot ask other computers to sync yet; it needs an update")
	case err != nil:
		return fmt.Errorf("could not ask your other computers to sync: %w", err)
	}
	_ = e.St.SetTime("syncreq", "device", at) // this computer just synced: its own background service has nothing to do
	fmt.Fprintln(out, "asked your other computers to sync: running ones start within about a minute, the others once they are on")
	return nil
}

func runOnMappings(ctx context.Context, e *engine.Engine, cmd string, ms []state.Mapping, explicit, changes bool, out, errw io.Writer) error {
	var failed bool
	var conflict *engine.ConflictError
	var tally syncTally
	// one heading per synced profile, then one indented block per browser copy of it
	ms = groupByLogical(ms)
	realOut := out
	lastLogical := ""
	for i, m := range ms {
		out = realOut
		if i == 0 || m.LogicalID != lastLogical {
			fmt.Fprintf(out, "== %s\n", textsafe.Clean(m.LogicalName))
		}
		lastLogical = m.LogicalID
		fmt.Fprintf(out, "  %s (%s)\n", m.Family, m.Path)
		out = &indentWriter{w: realOut}
		if cmd != "status" {
			// a profile whose key this device lacks is skipped, not an error (unless it was asked for by name)
			if err := e.CheckKey(ctx, m.LogicalID); err != nil {
				if de, ok := engine.IsDeleted(err); ok {
					fmt.Fprintf(out, "  skipped: deleted on the server (%s); it stopped syncing here and the local profile was kept (see: foxsync notices)\n", de.ID)
					if explicit {
						failed = true
					}
					continue
				}
				if nk, ok := engine.IsNeedKey(err); ok {
					fmt.Fprintf(out, "  skipped: %v\n", nk)
					if explicit {
						failed = true
					}
					continue
				}
			}
		}
		switch cmd {
		case "push":
			res, err := e.PushProfile(ctx, m)
			printPush(out, res)
			if err == nil {
				e.NoteRound(m)
			}
			if err != nil {
				var ce *engine.ConflictError
				if errors.As(err, &ce) {
					conflict = ce
				} else {
					fmt.Fprintf(errw, "error: %v\n", err)
					failed = true
				}
			}
		case "pull":
			res, err := e.PullProfile(ctx, m)
			for _, r := range res {
				switch {
				case r.Head == "":
					fmt.Fprintf(out, "  %-9s no snapshots on the server yet\n", r.Layer)
				default:
					fmt.Fprintf(out, "  %-9s head %s downloaded (%d new blobs)%s\n", r.Layer, r.Head, r.Blobs, map[bool]string{true: ", differs from local base - run restore to apply, or `foxsync sync`, which applies it when the browser is closed", false: ""}[r.New])
				}
			}
			if err != nil {
				fmt.Fprintf(errw, "error: %v\n", err)
				failed = true
			}
		case "sync":
			o := e.SyncProfile(ctx, m)
			printPush(out, o.Pushed)
			for _, r := range o.Pulled {
				fmt.Fprintf(out, "  pulled    %s head %s\n", r.Layer, r.Head)
			}
			if o.Applied != nil {
				printRestore(out, m, o.Applied)
			}
			if o.Note != "" {
				fmt.Fprintln(out, "  note:", o.Note)
			}
			// both directions, always (DESIGN section 20)
			sum := o.Summary()
			fmt.Fprintf(out, "  uploaded: %s\n  downloaded: %s\n", sum.Uploaded, sum.Downloaded)
			tally.add(sum.Kind)
			if o.Conflict != nil {
				conflict = o.Conflict
			}
			if o.Err != nil {
				fmt.Fprintf(errw, "error: %v\n", o.Err)
				failed = true
			}
		case "status":
			s, err := e.StatusProfile(ctx, m, changes)
			if err != nil {
				fmt.Fprintf(errw, "error: %v\n", err)
				failed = true
				continue
			}
			state := "closed"
			if s.InUse {
				state = "IN USE (" + s.Why + ")"
			}
			if !s.Exists {
				state = "directory missing"
			}
			fmt.Fprintf(out, "  browser: %s\n", state)
			if s.Deleted {
				fmt.Fprintf(out, "  DELETED ON THE SERVER: logical profile %s no longer exists; it stopped syncing here and the local profile was kept (see: foxsync notices)\n", m.LogicalID)
				if explicit {
					failed = true
				}
				continue
			}
			if s.NeedKey != nil {
				fmt.Fprintf(out, "  NEEDS KEY: %v\n", s.NeedKey)
				continue
			}
			for _, l := range s.Layers {
				line := fmt.Sprintf("  %-9s base=%s head=%s pulled=%s", l.Layer, dash(l.Base), dash(l.Head), dash(l.Pulled))
				switch {
				case l.Waiting != "":
					line += "  [a change waits]"
				case l.Base == l.Head && l.Waits:
					line += "  [a merge waits to be written here]"
				case l.Base == l.Head && l.Head != "":
					line += "  [in sync]"
				case l.Head != "" && l.Base != l.Head:
					line += "  [remote has newer]"
				case l.Head == "":
					line += "  [no remote snapshot]"
				}
				if l.Changed != nil {
					line += map[bool]string{true: "  [local changes]", false: "  [no local changes]"}[*l.Changed]
				}
				fmt.Fprintln(out, line)
				if len(l.Changes) > 0 {
					fmt.Fprintf(out, "            changed here: %s\n", engine.ChangeList(l.Changes, 0))
				}
				if l.Waiting != "" {
					fmt.Fprintf(out, "            %s\n", l.Waiting)
				}
				if len(l.Deferred) > 0 {
					fmt.Fprintf(out, "            deferred (browser holds a lock; sent when the browser closes): %s\n", strings.Join(l.Deferred, ", "))
				}
				for _, w := range l.Skipped {
					fmt.Fprintf(out, "            warning: %s\n", w)
				}
			}
		}
	}
	out = realOut
	if cmd == "sync" {
		tally.print(out)
	}
	if cmd == "push" || cmd == "sync" {
		_ = e.ReportVariants(ctx) // best effort: the GUI's device view; never fails a sync
	}
	if conflict != nil {
		return conflict
	}
	if failed {
		return &exitError{1, ""}
	}
	return nil
}

// groupByLogical keeps the order of first appearance and moves the copies of one synced profile together.
func groupByLogical(ms []state.Mapping) []state.Mapping {
	var order []string
	by := map[string][]state.Mapping{}
	for _, m := range ms {
		if _, ok := by[m.LogicalID]; !ok {
			order = append(order, m.LogicalID)
		}
		by[m.LogicalID] = append(by[m.LogicalID], m)
	}
	out := make([]state.Mapping, 0, len(ms))
	for _, id := range order {
		out = append(out, by[id]...)
	}
	return out
}

// indentWriter indents every line it writes by two spaces (a browser copy's lines sit under its heading).
type indentWriter struct {
	w   io.Writer
	mid bool
}

func (i *indentWriter) Write(p []byte) (int, error) {
	for _, b := range p {
		if !i.mid {
			if _, err := i.w.Write([]byte("  ")); err != nil {
				return 0, err
			}
			i.mid = true
		}
		if _, err := i.w.Write([]byte{b}); err != nil {
			return 0, err
		}
		if b == '\n' {
			i.mid = false
		}
	}
	return len(p), nil
}

// syncTally counts the outcomes of one `foxsync sync` run for its last line (the tray reads it).
type syncTally struct{ n, up, down, same, deferred, bad int }

func (t *syncTally) add(kind string) {
	t.n++
	switch kind {
	case "uploaded":
		t.up++
	case "downloaded":
		t.down++
	case "both":
		t.up++
		t.down++
	case "deferred":
		t.deferred++
	case "nothing":
		t.same++
	default:
		t.bad++
	}
}

func (t *syncTally) print(out io.Writer) {
	fmt.Fprintf(out, "summary: %d profile(s) synced at %s: %d uploaded, %d downloaded, %d unchanged, %d with deferred files, %d problem(s)\n",
		t.n, time.Now().Format("15:04:05"), t.up, t.down, t.same, t.deferred, t.bad)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func printPush(out io.Writer, res []engine.LayerResult) {
	defer printDeferred(out, res)
	for _, r := range res {
		switch r.Status {
		case engine.StPushed:
			fmt.Fprintf(out, "  %-9s pushed snapshot %s\n", r.Layer, r.Snapshot)
		case engine.StUnchanged:
			fmt.Fprintf(out, "  %-9s unchanged %s\n", r.Layer, r.Detail)
		case engine.StBehind:
			fmt.Fprintf(out, "  %-9s no local changes; remote head %s is newer (pull/restore)\n", r.Layer, r.Head)
		case engine.StConflict:
			fmt.Fprintf(out, "  %-9s CONFLICT %s\n", r.Layer, r.Detail)
		case engine.StMerged:
			fmt.Fprintf(out, "  %-9s merged: snapshot %s (%s)\n", r.Layer, r.Snapshot, r.Detail)
			if r.Applied != nil {
				fmt.Fprintf(out, "            merged state applied locally; backup %s\n", r.Applied.Backup)
			}
		}
		if (r.Status == engine.StPushed || r.Status == engine.StMerged) && len(r.Changed) > 0 {
			fmt.Fprintf(out, "            changed: %s\n", engine.ChangeList(r.Changed, 0))
		}
	}
}

// printUnreadable names browsers that are installed in a way foxsync cannot read, instead of leaving them out.
func printUnreadable(out io.Writer, home string, extra []discover.Root) {
	for _, u := range discover.UnreadableBrowsers(home, extra) {
		if u.Browser == "" { // one sentence for several browsers
			fmt.Fprintf(out, "  %s\n", u.Why)
			continue
		}
		fmt.Fprintf(out, "  not listed: %s: %s\n", discover.BrowserTitle(u.Browser), u.Why)
	}
}

// printNotYet says what a Chrome-family profile does not take along yet.
func printNotYet(out io.Writer, browser string) {
	if discover.IsChromium(browser) {
		fmt.Fprintln(out, "  not synced yet for Chrome-family browsers: passwords, sign-ins (cookies), open tabs and the data of extensions")
	}
}

// printDeferred prints one line per profile for files a running browser held locked.
func printDeferred(out io.Writer, res []engine.LayerResult) {
	if d := engine.DeferredOf(res); len(d) > 0 {
		fmt.Fprintf(out, "  deferred (browser holds a lock; sent when the browser closes): %s\n", strings.Join(d, ", "))
	}
	for _, w := range engine.SkippedOf(res) {
		fmt.Fprintf(out, "  warning: %s\n", w)
	}
}

func printRestore(out io.Writer, m state.Mapping, r *engine.RestoreResult) {
	fmt.Fprintf(out, "  restored %s: %d files written, %d removed; backup %s\n", m.Path, r.Apply.Written, r.Apply.Deleted, r.Backup)
	for l, sid := range r.Applied {
		fmt.Fprintf(out, "    %-9s -> %s\n", l, sid)
	}
	if b := r.Apply.Bookmarks; b != nil {
		fmt.Fprintf(out, "    bookmarks: %d inserted, %d updated, %d removed\n", b.Inserted, b.Updated, b.Deleted)
	}
	for _, w := range r.Apply.Warnings {
		fmt.Fprintf(out, "    warning: %s\n", w)
	}
}

// daemonLogWriter writes each daemon log line to the log file and, as far as it works, to stderr. A daemon started by
// Task Scheduler or the Run key on Windows (foxsyncw.exe, or foxsync.exe after HideConsole) has no usable stderr, and
// io.MultiWriter stops at the first writer that fails: with stderr first, daemon.log stayed empty there.
func daemonLogWriter(errw, file io.Writer) io.Writer { return io.MultiWriter(file, bestEffort{errw}) }

// bestEffort writes to w and ignores its errors.
type bestEffort struct{ w io.Writer }

func (b bestEffort) Write(p []byte) (int, error) {
	_, _ = b.w.Write(p)
	return len(p), nil
}

func cmdDaemon(ctx context.Context, st *state.State, interval, poll int, tick, pushEvery, pollEvery time.Duration, errw io.Writer) error {
	// asked at every try: whoever stops the background sync takes a free lock for "stopped" and withdraws the request
	unlock, err := st.InstanceLock("daemon.lock", state.InstanceWait, func() bool { return service.StopRequested(st.Env) })
	if err != nil {
		if errors.Is(err, state.ErrLocked) {
			fmt.Fprintln(errw, `ts=`+time.Now().UTC().Format(time.RFC3339)+` level=info msg="another daemon is running; exiting"`)
			return nil // single instance (cron watchdog case)
		}
		return err
	}
	defer unlock()
	if service.StopRequested(st.Env) {
		return nil // being stopped: a program that just restarted itself leaves too
	}
	// which process holds the lock: foxsync doctor on Windows cannot ask the system for that (best effort)
	_ = fsutil.WriteFileAtomic(st.DataPath("daemon.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
	o := daemon.Options{Log: errw, Tick: tick, Version: version, Exe: exePath, NotifyAt: daemonNotifyAt(st)}
	o.StopRequested = func() bool { return service.StopRequested(st.Env) }
	o.StopSoft = service.StopSoft
	// a binary installed by hand (foxsync update, the GUI, the tray, --rollback) is picked up within a tick
	o.Restart = func(log func(string, ...any)) { restartSelf(st, log) }
	o.BinaryReplaced = func() bool { return release.Replaced(exePath) }
	if !release.IsDev(version) {
		o.AutoUpdate = func(ctx context.Context) (bool, string, error) { return daemonAutoUpdate(ctx, st) }
		o.CheckUpdate = func(ctx context.Context) (string, bool, error) { return daemonCheckUpdate(ctx, st) }
	}
	if lf, err := st.DaemonLog(); err == nil { // the GUI shows the tail of this file
		defer lf.Close()
		o.Log = daemonLogWriter(errw, lf)
	}
	if interval > 0 {
		o.PushEvery = time.Duration(interval) * time.Minute
	}
	if poll > 0 {
		o.PollEvery = time.Duration(poll) * time.Minute
	}
	if pushEvery > 0 {
		o.PushEvery = pushEvery
	}
	if pollEvery > 0 {
		o.PollEvery = pollEvery
	}
	defer diag.For(st).Started()()
	ensureMenu(st, errw)
	showTray(st, errw)
	return daemon.New(st, o).Run(ctx)
}

func cmdUI(ctx context.Context, st *state.State, args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	port := fs.Int("port", 0, "port on 127.0.0.1 (default: random)")
	noOpen := fs.Bool("no-open", false, "print the address instead of opening a browser")
	idle := fs.Int("idle", 60, "exit after this many idle minutes")
	resume := fs.Bool("resume", false, "internal: continue the session (port and token) of a server that just handed over after an update")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	if *port < 0 || *port > 65535 {
		return usageErr("--port must be 0-65535")
	}
	opts := localui.Options{Port: *port, Idle: time.Duration(*idle) * time.Minute, Version: version, Commit: commitID(), Exe: exePath, Update: func(ctx context.Context) (map[string]any, error) { return updateInfo(ctx, st) }, Install: func(ctx context.Context, out io.Writer) error {
		return diagUpdated(st, nil, cmdUpdate(ctx, st, nil, out, io.Discard))
	}, Assets: uiassets.FS(), Log: errw, BinaryReplaced: func() bool { return release.Replaced(exePath) }}
	if platform.Starter(exePath) { // the computer-wide program: it installs, and never removes itself
		if notInstalled(st) {
			opts.InstallFor = installForPage(st)
			opts.Repair = brokenOwn(st.Env)
		}
	}
	opts.Handover = func(port int) error { return handOverUI(st, *idle) }
	opts.EnsureDaemon = func() { ensureDaemon(st, errw) }
	opts.EnsureDesktop = func() { ensureDesktop(st, errw) }
	opts.EnableService = func() error { return enableService(st) }
	if runtime.GOOS == "windows" {
		opts.SignIn = func() service.SignIn { return service.SignInState(st.Env) }
		opts.SetSignIn = func(on bool) error { return service.SetSignIn(st.Env, exePath, on) }
	}
	opts.Uninstall = func(ctx context.Context, forget bool, log func(string)) (any, error) {
		return uninstall.Run(ctx, st, uninstall.Options{Exe: exePath, Forget: forget, OwnLog: "ui.log", Log: log})
	}
	if platform.Starter(exePath) {
		opts.Uninstall = nil
	}
	pageRepair(st, &opts) // Linux: Repair and Remove on the page (DESIGN section 114)
	var srv *localui.Server
	var err error
	if *resume {
		// the program that replaced the old server asked for the same port and session, so a browser tab that is
		// still open reconnects by itself; the old server may need a moment to let go of the port
		if sess, lerr := st.LoadUISession(); lerr == nil {
			if p, tok, ok := localui.ParseSession(sess); ok {
				ro := opts
				ro.Port, ro.Token = p, tok
				for i := 0; i < 50; i++ {
					if srv, err = localui.New(st, ro); err == nil {
						break
					}
					srv = nil
					time.Sleep(200 * time.Millisecond)
				}
			}
		}
		if srv == nil {
			fmt.Fprintln(errw, "foxsync ui: could not take over the previous port and session; using a new one")
		}
	}
	if srv == nil {
		if srv, err = localui.New(st, opts); err != nil {
			return err
		}
	}
	url := srv.URL()
	// lets `foxsync gui` and the tray reuse this server instead of starting another one
	_ = st.SaveUISession(state.UISession{URL: url, PID: os.Getpid(), Starter: platform.Starter(exePath)})
	defer func() {
		if !srv.KeepSession() { // after an update restart the successor owns the file
			st.ClearUISession(os.Getpid())
		}
	}()
	launch := srv.LaunchURL("")
	fmt.Fprintf(out, "foxsync ui: %s\n", launch)
	fmt.Fprintln(out, "This address works once and for a minute; for a new one run: foxsync gui. Press Ctrl+C to stop.")
	if !*noOpen && localui.NoBrowser() {
		fmt.Fprintln(errw, "FOXSYNC_NO_BROWSER is set; open the address above in your browser")
	} else if !*noOpen && !*resume {
		if err := localui.Open(launch); err != nil {
			fmt.Fprintln(errw, "could not open a browser; open the address above in your browser")
		}
	}
	err = srv.Run(ctx)
	if srv.Forgotten() {
		// what this process itself kept open or wrote while the page showed the result (Windows cannot delete an open file)
		_ = os.Stdout.Close()
		_ = os.Stderr.Close()
		_ = uninstall.RemoveOwnDir(st.Env.DataDir)
		_ = uninstall.RemoveOwnDir(st.Env.ConfigDir)
	}
	return err
}

// handOverUI starts the replacement GUI server (the program file on disk, now the new version) on the port and
// session of the one that is shutting down. Detached, so it outlives this process; --resume keeps loopback, the
// token checks and the one-time launch codes exactly as for any server (a launch code is never reused: only the
// already established session token carries over).
func handOverUI(st *state.State, idle int) error {
	if exePath == "" || !filepath.IsAbs(exePath) {
		return errors.New("unknown program path")
	}
	cmd := exec.Command(exePath, "ui", "--no-open", "--resume", "--idle", fmt.Sprint(idle))
	cmd.Stdin, cmd.Stdout = nil, nil
	if lf, err := os.OpenFile(st.Env.DataDir+"/ui.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		cmd.Stderr = lf
		defer lf.Close()
	}
	platform.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// ensureDaemon starts the background sync when this computer is set up and it is not running (see service.Ensure);
// ensureDesktop puts the application-menu entry back when it is missing. Both only log.
func ensureDaemon(st *state.State, log io.Writer) {
	if autoRepairOff() {
		return
	}
	if _, err := service.Ensure(st, exePath, log); err != nil {
		fmt.Fprintf(log, "service: %v\n", err)
	}
}

// autoRepairOff: no automatic repairs when the program path is unknown; for a development build run from a
// checkout (it never installs services into the real home directory); and in e2e runs (FOXSYNC_TEST=1) unless a
// scenario opts in with FOXSYNC_TEST_AUTOREPAIR=1, so a GUI server that merely starts in some scenario does not
// start daemons the scenario did not ask for. systemctl is never run under FOXSYNC_HOME either way.
func autoRepairOff() bool {
	if exePath == "" || platform.Starter(exePath) { // nothing of a starter is set up to run by itself
		return true
	}
	if testknob.On() {
		return os.Getenv("FOXSYNC_TEST_AUTOREPAIR") != "1"
	}
	return release.IsDev(version) && os.Getenv("FOXSYNC_HOME") == ""
}

// enableService is `foxsync install-service` for the GUI's "Turn background sync back on": install the automatic
// scheduler entry, clear the "removed on purpose" mark and make sure a daemon runs.
func enableService(st *state.State) error {
	if exePath == "" {
		return errors.New("unknown program path")
	}
	// Windows: turning the sync on starts it; starting at sign-in is asked for on its own (service.SetSignIn)
	if runtime.GOOS != "windows" {
		if _, err := service.Install(st.Env, exePath, service.Options{}); err != nil {
			return err
		}
	}
	_ = service.SetOptOut(st.Env, "service", false)
	if autoRepairOff() {
		return nil
	}
	_, err := service.Ensure(st, exePath, io.Discard)
	return err
}

// ensureMenu keeps one foxsync in the menu (desktop.Menu). On Windows only the installed copy owns the shortcut.
func ensureMenu(st *state.State, log io.Writer) {
	if autoRepairOff() || runtime.GOOS == "windows" && !strings.EqualFold(filepath.Dir(exePath), filepath.Clean(installDir(st.Env))) {
		return
	}
	done, err := desktop.Menu(st.Env, exePath, service.OptOut(st.Env, "desktop"))
	if err != nil {
		fmt.Fprintf(log, "menu entry: %v\n", err)
	}
	for _, d := range done {
		fmt.Fprintln(log, "menu entry:", d)
	}
}

func ensureDesktop(st *state.State, log io.Writer) {
	if autoRepairOff() {
		return
	}
	ensureMenu(st, log)
	if _, err := desktop.Ensure(st.Env, exePath, service.OptOut(st.Env, "desktop")); err != nil {
		fmt.Fprintf(log, "desktop: %v\n", err)
	}
}

// printKeyStatus refreshes the keyring from the server and reports keys this device holds and the
// profiles it cannot use for lack of a key.
func printKeyStatus(ctx context.Context, e *engine.Engine, out, errw io.Writer) {
	r, err := e.RefreshKeys(ctx)
	if err != nil {
		fmt.Fprintf(errw, "warning: could not refresh keys from the server: %v\n", err)
		r = e.KeyStatus()
	}
	if len(r.AccountKeys) > 0 || len(r.Held) > 0 {
		fmt.Fprintf(out, "keys: this computer holds %d of %d account key(s)\n", len(r.Held), len(r.AccountKeys))
	}
	held := map[string]bool{}
	for _, id := range r.OnServer {
		held[id] = true
	}
	for _, id := range r.Held {
		switch {
		case held[id]:
			fmt.Fprintf(out, "  key %s: the server has this computer's copy\n", id)
		default:
			fmt.Fprintf(out, "  key %s: the server has NO copy for this computer (it cannot share this key onward, and the website shows it as missing)\n", id)
		}
	}
	for _, i := range r.Issues {
		fmt.Fprintf(out, "  key %s: could not register this computer's copy: %s\n", i.KeyID, textsafe.Clean(i.Message))
	}
	if len(r.Registered) > 0 {
		fmt.Fprintf(out, "registered this computer's copy of %d key(s) with the server\n", len(r.Registered))
	}
	if len(r.Unconfirmed) > 0 {
		fmt.Fprintf(out, "ATTENTION: the server offered this computer %d key(s) it does not trust (no endorsement from a key it trusts). They are NOT used.\n", len(r.Unconfirmed))
		fmt.Fprint(out, engine.DescribePending(r.Unconfirmed))
		fmt.Fprintln(out, "  If you just shared a key from another computer, type the check code it shows: foxsync key confirm <code>")
		fmt.Fprintln(out, "  Otherwise do not confirm it: the server may have made the key itself.")
	}
	if r.PrimaryNote != "" {
		fmt.Fprintf(out, "NOTE: %s\n", r.PrimaryNote)
	}
	if len(r.Needs) > 0 {
		fmt.Fprintf(out, "%d profile(s) need a key this computer does not have:\n", len(r.Needs))
		for _, n := range r.Needs {
			fmt.Fprintf(out, "  %s (%s) needs key %s\n", textsafe.Clean(n.Name), n.ProfileID, n.KeyID)
		}
		fmt.Fprintln(out, "  share the key from a computer that has it (foxsync share-key, or Computers > Share key in the GUI)")
		fmt.Fprintln(out, "  or run: foxsync unlock --recovery-key <key>")
	}
}

func cmdShareKey(ctx context.Context, e *engine.Engine, pos []string, fingerprint string, out io.Writer) error {
	if len(pos) == 0 {
		ds, err := e.API.AwaitingKey(ctx)
		if err != nil {
			return err
		}
		if len(ds) == 0 {
			fmt.Fprintln(out, "no computer of your account is waiting for a key")
			return nil
		}
		fmt.Fprintln(out, "computers missing keys (compare the fingerprint on THAT computer, then run: foxsync share-key <id> --fingerprint <XXXX-XXXX-XXXX-XXXX>):")
		for _, d := range ds {
			fmt.Fprintf(out, "  %s  %-20s  missing %d key(s)\n", d.ID, textsafe.Clean(d.Name), len(d.Missing))
		}
		return nil
	}
	if len(pos) != 1 || fingerprint == "" {
		return usageErr("usage: foxsync share-key <device id> --fingerprint <XXXX-XXXX-XXXX-XXXX>")
	}
	res, err := e.WrapKeyFor(ctx, pos[0], "", fingerprint)
	if res != nil {
		for _, k := range res.Shared {
			fmt.Fprintf(out, "shared key %s\n", k)
		}
		for _, c := range res.Codes {
			fmt.Fprintf(out, "key check code for %s: %s\n", c.KeyID, c.Code)
		}
		if len(res.Codes) > 0 {
			fmt.Fprintln(out, "Now type this code on the new computer. If it is refused there, do not go on: the server may have swapped the key.")
		}
		for _, n := range res.Notes {
			fmt.Fprintf(out, "note: %s\n", n)
		}
	}
	return err
}

// cmdGUI opens the GUI in the browser, starting the local server when none runs. On a device that is not
// enrolled yet the GUI shows the first-run walkthrough; --server records where to enrol.
func cmdGUI(ctx context.Context, st *state.State, args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("gui", flag.ContinueOnError)
	server := fs.String("server", "", "server origin to enrol at (only used while this computer is not connected)")
	ask := fs.String("ask", "", "server (host[:port]) to ask about on the page first: nothing is saved or contacted before the yes")
	noOpen := fs.Bool("no-open", false, "print the address instead of opening a browser")
	copyLink := fs.Bool("copy", false, "copy a one-time address (valid 5 minutes) to the clipboard instead of opening a browser, to paste into another browser")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	route := ""
	if *ask != "" {
		origin, ok := link.Parse("foxsync://connect/" + *ask)
		if !ok || *server != "" {
			return usageErr("--ask takes the host of a server, and not together with --server")
		}
		cfg, err := st.LoadConfig()
		if err != nil {
			return err
		}
		if cfg.DeviceID == "" || setup.Origin(cfg.Server) != origin {
			route = "/connect-to?server=" + setup.Shown(origin)
		}
	} else if p := setup.AdminServer(); p != "" {
		cfg, err := st.LoadConfig()
		if err != nil {
			return err
		}
		if cfg.DeviceID == "" { // an administrator's address is not the person's to choose
			if *server != "" && setup.Origin(*server) != p {
				fmt.Fprintf(out, "Your administrator set the server of this computer to %s; %s was not used.\n", p, *server)
			}
			*server = p
		}
	}
	if *server != "" {
		base, err := api.ParseServer(*server)
		if err != nil {
			return usageErr("%v", err)
		}
		cfg, err := st.LoadConfig()
		if err != nil {
			return err
		}
		if cfg.DeviceID != "" && setup.Origin(cfg.Server) != setup.Origin(base.String()) {
			route = "/settings" // where the address is changed
			fmt.Fprintf(out, "This computer is set up with %s, not %s. The address was not changed.\nTo change it: in foxsync, Settings, Change address (or run: foxsync enroll --server %s).\n", cfg.Server, base.String(), base.String())
		}
		if cfg.DeviceID == "" && setup.Origin(cfg.Server) != setup.Origin(base.String()) {
			srv := base.String()
			cfg.Server = srv
			if _, err := st.UpdateConfig(func(c *state.Config) error { c.Server = srv; return nil }); err != nil {
				return err
			}
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	wake(st, errw)
	if _, err := localui.EnsureServer(ctx, st, exe); err != nil {
		return err
	}
	if *copyLink {
		url, err := localui.LaunchURLLong(ctx, st, route)
		if err != nil {
			return err
		}
		if cerr := clipboard.Copy(url); cerr != nil {
			fmt.Fprintf(errw, "could not copy to the clipboard (%v); open this address in a browser on this computer:\n", cerr)
			fmt.Fprintln(out, url)
		} else {
			fmt.Fprintln(out, "Link copied: paste it into any browser on this computer. It works once, within 5 minutes.")
		}
		return nil
	}
	url, err := localui.LaunchURL(ctx, st, route)
	if err != nil {
		return err
	}
	if !*noOpen && localui.OpenBrowser(url) {
		fmt.Fprintln(out, "foxsync is open in your browser.")
		return nil
	}
	if !*noOpen && !localui.HasDisplay() {
		fmt.Fprintln(errw, "no graphical session found (are you on SSH?); open this address in a browser on this computer:")
	}
	fmt.Fprintln(out, url)
	fmt.Fprintln(out, "This address works once and for a minute; run foxsync gui again for a new one.")
	return nil
}

func cmdTray(ctx context.Context, st *state.State, args []string, errw io.Writer) error {
	fs := flag.NewFlagSet("tray", flag.ContinueOnError)
	wait := fs.Duration("wait", 45*time.Second, "how long to wait for a system tray to appear at login")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	o := tray.Options{St: st, Exe: exe, Version: version, WatcherWait: *wait, Log: errw, EnsureDaemon: func() { ensureDaemon(st, errw) }, EnsureDesktop: func() { ensureDesktop(st, errw) }}
	trayIsTheProgram(&o, st, errw)
	err = tray.Run(ctx, o)
	if errors.Is(err, tray.ErrNoTray) {
		// no tray (e.g. GNOME without the AppIndicator extension, or no desktop at all): not an error, the
		// application-menu entry still opens the GUI
		if isTTY(os.Stderr) {
			fmt.Fprintln(errw, "foxsync tray: no system tray found; use the foxsync entry in the application menu")
		}
		return nil
	}
	return err
}

// cmdSettings shows (and with flags changes) the account-wide sync settings and the effective values.
func cmdSettings(ctx context.Context, e *engine.Engine, args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("settings", flag.ContinueOnError)
	push := fs.String("push-every", "", "minutes between uploads while a browser is open (1-240), or default")
	poll := fs.String("poll-every", "", "minutes between checks for changes (1-60), or default")
	paused := fs.String("paused", "", "true or false: pause / resume all syncing of the account")
	auto := fs.String("auto-update", "", "on, off or default: the account's \"install updates automatically\"")
	devAuto := fs.String("device-auto-update", "", "account, always or never: this computer's own override of that setting (stored locally)")
	trashDays := fs.String("trash-days", "", "N or off: remove trashed profile folders older than N days (this computer only; off = keep forever, the default)")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	patch := map[string]any{}
	minutes := func(name, v string) error {
		if v == "" {
			return nil
		}
		key := strings.ReplaceAll(name, "-", "_") + "_min"
		if v == "default" {
			patch[key] = nil
			return nil
		}
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err != nil || fmt.Sprint(n) != v {
			return usageErr("--%s needs a whole number of minutes or \"default\"", name)
		}
		patch[key] = n
		return nil
	}
	if err := minutes("push-every", *push); err != nil {
		return err
	}
	if err := minutes("poll-every", *poll); err != nil {
		return err
	}
	switch *paused {
	case "":
	case "true", "false":
		patch["paused"] = *paused == "true"
	default:
		return usageErr("--paused needs true or false")
	}
	switch *auto {
	case "":
	case "on", "off":
		patch["auto_update"] = *auto == "on"
	case "default":
		patch["auto_update"] = nil
	default:
		return usageErr("--auto-update needs on, off or default")
	}
	if *devAuto != "" {
		if !state.ValidDeviceAutoUpdate(*devAuto) {
			return usageErr("--device-auto-update needs account, always or never")
		}
		if err := e.St.SetDeviceAutoUpdate(*devAuto); err != nil {
			return err
		}
		fmt.Fprintf(out, "this computer: automatic updates %s\n", map[string]string{state.DeviceAccount: "follow the account setting", state.DeviceAlways: "always on", state.DeviceNever: "never"}[*devAuto])
	}
	if *trashDays != "" {
		n := 0
		if *trashDays != "off" {
			if _, err := fmt.Sscanf(*trashDays, "%d", &n); err != nil || fmt.Sprint(n) != *trashDays || n < 1 || n > state.MaxTrashDays {
				return usageErr("--trash-days needs a number of days (1-%d) or \"off\"", state.MaxTrashDays)
			}
		}
		if err := e.St.SetTrashDays(n); err != nil {
			return err
		}
		if n == 0 {
			fmt.Fprintln(out, "this computer: the trash is kept until you remove things by hand")
		} else {
			fmt.Fprintf(out, "this computer: the background sync removes trashed profiles older than %d days (once a day, logged)\n", n)
		}
	}
	if len(patch) > 0 {
		if err := e.API.PutSettings(ctx, patch); err != nil {
			return err
		}
		fmt.Fprintln(out, "settings saved on the server; every computer picks them up within a minute")
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	sc, err := e.API.SyncConfig(cctx)
	note := ""
	if err != nil {
		fmt.Fprintf(errw, "warning: could not reach the server (%v); showing the last known settings\n", err)
	} else {
		cur := e.St.LoadSyncSettings()
		cur.PushEveryMin, cur.PollEveryMin, cur.Paused, cur.AutoUpdate, cur.FetchedAt = sc.Settings.PushEveryMin, sc.Settings.PollEveryMin, sc.Settings.Paused, sc.Settings.AutoUpdate, time.Now().UnixMilli()
		_ = e.St.SaveSyncSettings(cur)
	}
	set := e.St.LoadSyncSettings()
	pu, po := e.St.EffectiveIntervals(e.Cfg, 0, 0)
	fmt.Fprintf(out, "upload while a browser is open:  every %d min  (%s)\n", pu.Minutes, pu.Source)
	fmt.Fprintf(out, "check for changes:               every %d min  (%s)\n", po.Minutes, po.Source)
	fmt.Fprintf(out, "all syncing paused (account):    %s\n", yn(set.Paused))
	printAutoUpdate(out, e.St, e.Pol.AutoUpdateEnabled())
	printChannel(out, e.St)
	if n := e.St.TrashDays(); n > 0 {
		fmt.Fprintf(out, "trash (this computer):           removed after %d days\n", n)
	} else {
		fmt.Fprintf(out, "trash (this computer):           kept until removed by hand\n")
	}
	if set.FetchedAt > 0 {
		note = time.UnixMilli(set.FetchedAt).Format("2006-01-02 15:04:05")
	} else {
		note = "never"
	}
	fmt.Fprintf(out, "settings last read from server:  %s\n", note)
	fmt.Fprintln(out, "(a daemon started with --interval/--push-every/--poll-every uses those flags instead)")
	return nil
}

// cmdExtensions: the extensions from a browser's store of the linked Chrome-family profiles, and the switch for
// installing them by itself (design 112).
// itemKind is the word for a store item.
func itemKind(kind string) string {
	if kind == "theme" {
		return "theme"
	}
	return "extension"
}

// extensionsHead is the first line of a profile's list. Where foxsync installs nothing there is no switch to report.
func extensionsHead(m state.Mapping, st *engine.StoreStatus) string {
	how := "installing by itself: off"
	switch {
	case st.ListOnly:
		how = "listed only: foxsync installs none on this system"
	case st.Auto:
		how = "installing by itself: on"
	}
	return fmt.Sprintf("%s (%s), %s", m.LogicalName, m.Path, how)
}

func cmdExtensions(e *engine.Engine, args []string, out io.Writer) error {
	const usage = "usage: foxsync extensions [<local-profile>] [--auto on|off]"
	fs := flag.NewFlagSet("extensions", flag.ContinueOnError)
	auto := fs.String("auto", "", "on or off: install them by themselves")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 || (*auto != "" && (*auto != "on" && *auto != "off" || len(pos) != 1)) {
		return usageErr(usage)
	}
	ms := e.Cfg.Mappings
	if len(pos) == 1 {
		if ms, err = e.Mappings(pos[0]); err != nil {
			return err
		}
	}
	for _, m := range ms {
		if *auto != "" {
			if err := e.SetStoreAuto(m, *auto == "on"); err != nil {
				return err
			}
		}
		st := e.StoreStatusOf(m)
		if st == nil {
			continue
		}
		fmt.Fprintln(out, extensionsHead(m, st))
		if st.Note != "" {
			fmt.Fprintln(out, " ", st.Note)
		}
		for _, it := range st.Items {
			state := map[string]string{engine.StoreInstalled: "installed", engine.StoreWaiting: "waiting for the browser's next start", engine.StoreByHand: "to be installed by hand"}[it.State]
			name := it.Name
			if name == "" {
				name = "Unknown " + itemKind(it.Kind)
			}
			fmt.Fprintf(out, "  %s: %s  %s  %s\n", state, name, it.Link, it.Why)
		}
		if len(st.Items) == 0 {
			fmt.Fprintln(out, "  no extensions from a store in this synced profile")
		}
	}
	return nil
}

// cmdHistory: a synced profile's choice to share history between its Chrome-family browsers (design 115).
func cmdHistory(e *engine.Engine, args []string, out io.Writer) error {
	const usage = "usage: foxsync history [<local-profile>] [--other-browsers on|off]"
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	choice := fs.String("other-browsers", "", "on or off")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 || (*choice != "" && (*choice != "on" && *choice != "off" || len(pos) != 1)) {
		return usageErr(usage)
	}
	ms := e.Cfg.Mappings
	if len(pos) == 1 {
		if ms, err = e.Mappings(pos[0]); err != nil {
			return err
		}
	}
	for _, m := range ms {
		if *choice != "" {
			if err := e.SetOtherHistory(m, *choice == "on"); err != nil {
				return err
			}
		}
		st := e.OtherHistoryOf(m)
		if st == nil {
			continue
		}
		sw := "off"
		if st.On {
			sw = "on"
		}
		fmt.Fprintf(out, "%s (%s), history of other browsers: %s\n", m.LogicalName, m.Path, sw)
		if st.Note != "" {
			fmt.Fprintln(out, " ", st.Note)
		}
	}
	fmt.Fprint(out, "\nThe choice holds for the synced profile: all its browsers and computers, from their next sync. When on, pages\n"+
		"visited in its other browsers are added to each one's history while it is closed. Chrome-family browsers only.\n"+
		"Deleting a page does not delete it in browsers that already have it, but it is not passed on to others.\n")
	return nil
}

// cmdProfile: foxsync profile create | copy | delete (the same engine calls as the GUI's profile management).
func cmdProfile(ctx context.Context, e *engine.Engine, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return usageErr("usage: foxsync profile create|copy|delete|register|trash|restore-trash ... (see foxsync help)")
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("profile "+sub, flag.ContinueOnError)
	fam := fs.String("family", "", "firefox, waterfox, chromium, chrome, brave, vivaldi, edge, opera or operagx")
	name := fs.String("name", "", "name of the new profile (delete: the exact name of the profile, as a second check)")
	root := fs.String("root", "", "a profile folder of that browser (default: the one with a profiles.ini)")
	yes := fs.Bool("yes", false, "delete: really do it")
	alsoServer := fs.Bool("also-server", false, "delete: also start deleting the synced copy from the server (confirmed in the website)")
	noOpen := fs.Bool("no-open", false, "delete --also-server: only print the website address")
	pos, err := parse(fs, rest)
	if err != nil {
		return err
	}
	switch sub {
	case "create":
		if len(pos) != 0 || *fam == "" || *name == "" {
			return usageErr("usage: foxsync profile create --family firefox|waterfox|chromium|chrome|brave|vivaldi|edge|opera|operagx --name <name> [--root <dir>]")
		}
		r, err := e.CreateEmptyProfile(*fam, *name, *root)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "created empty %s profile %q at %s (%s)\n", r.Family, r.Name, r.Path, regDesc(r.Family, r.Root))
		for _, w := range r.Warnings {
			fmt.Fprintf(out, "  note: %s\n", w)
		}
		return nil
	case "copy":
		if len(pos) != 1 || *fam == "" || *name == "" {
			return usageErr("usage: foxsync profile copy <synced-profile> --family firefox|waterfox|chromium|chrome|brave|vivaldi|edge|opera|operagx --name <name> [--root <dir>]")
		}
		r, err := e.CopyIntoNewProfile(ctx, pos[0], *fam, *name, *root)
		if r != nil && r.Path != "" {
			fmt.Fprintf(out, "copied %q into new %s profile %q at %s\n", r.Logical, r.Family, r.Name, r.Path)
			if r.Restore != nil {
				printRestore(out, state.Mapping{Path: r.Path}, r.Restore)
			}
			for _, w := range r.Warnings {
				fmt.Fprintf(out, "  note: %s\n", w)
			}
		}
		return err
	case "add-to-switcher":
		if len(pos) != 1 {
			return usageErr("usage: foxsync profile add-to-switcher <local-profile>  (lists a profile that only profiles.ini knows in the browser's profile switcher; the browser must be closed)")
		}
		res, p, err := e.AddToSwitcher(pos[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s profile %q is in the Profile Groups store now; restart the browser to see it in the profile switcher\n", p.Family, p.Name)
		if res.StoreBackup != "" {
			fmt.Fprintf(out, "  store backup: %s\n", res.StoreBackup)
		}
		if res.IniBackup != "" {
			fmt.Fprintf(out, "  removed its duplicate profiles.ini entry (backup %s)\n", res.IniBackup)
		}
		if res.IniKept != "" {
			fmt.Fprintf(out, "  note: %s\n", res.IniKept)
		}
		return nil
	case "register":
		if len(pos) != 1 {
			return usageErr("usage: foxsync profile register <folder> [--name <name>]  (lists an unregistered profile folder in profiles.ini and the Profile Groups store)")
		}
		r, err := e.RegisterStray(pos[0], *name)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "registered %s profile %q at %s\n", r.Family, r.Name, r.Path)
		return nil
	case "trash":
		return cmdTrash(ctx, e, append([]string{"list"}, pos...), in, out)
	case "restore-trash":
		if len(pos) != 1 {
			return usageErr("usage: foxsync trash restore <entry-or-name>  (see: foxsync trash list)")
		}
		return cmdTrash(ctx, e, []string{"restore", pos[0]}, in, out)
	case "delete":
		if len(pos) != 1 {
			return usageErr("usage: foxsync profile delete <local-profile> --yes [--name <exact name>]")
		}
		if !*yes {
			return usageErr("this moves the profile folder to foxsync's trash and takes it out of the browser's profile list; add --yes to do it")
		}
		r, err := e.DeleteLocalProfile(pos[0], *name, *name != "")
		if r != nil {
			list := "profiles.ini"
			if discover.IsChromium(r.Family) {
				list = "Local State"
			}
			fmt.Fprintf(out, "deleted %s profile %q: folder moved to %s (%s saved as %s)\n", r.Family, r.Name, r.Trash, list, r.IniBackup)
			if r.StoreBackup != "" {
				fmt.Fprintf(out, "  removed from the Profile Groups store (copy: %s)\n", r.StoreBackup)
			}
			if r.Unlinked != "" {
				fmt.Fprintf(out, "  stopped syncing with synced profile %q (the synced data on the server is untouched)\n", r.Unlinked)
			}
			if *alsoServer {
				if r.LogicalID == "" {
					fmt.Fprintln(out, "  --also-server: this profile was not synced, so there is no synced copy to delete")
				} else {
					u := e.ServerDeleteURL(r.LogicalID)
					fmt.Fprintf(out, "  to delete the synced copy %q from the server, confirm it in the website (your own login; nothing is deleted until you do):\n  %s\n", r.Unlinked, u)
					if !*noOpen && localui.OpenBrowser(u) {
						fmt.Fprintln(out, "  (opened in your browser)")
					}
				}
			}
		}
		return err
	}
	return usageErr("unknown profile command %q", sub)
}

// printNotices lists the "deleted on the server" notices of this computer (nothing when there are none).
func printNotices(out io.Writer, st *state.State) {
	for _, n := range st.Notices() {
		when := "an unknown date"
		if n.DeletedAt > 0 {
			when = time.UnixMilli(n.DeletedAt).Format("2006-01-02")
		}
		fmt.Fprintf(out, "NOTICE %s: %q was deleted from the server on %s. The %s profile %q on this computer (%s) stopped syncing and was kept.\n", n.ID, n.LogicalName, when, n.Family, n.LocalName, n.Path)
		fmt.Fprintf(out, "  keep it as a normal profile: foxsync notices --dismiss %s\n  move it to the trash:        foxsync profile delete %q --yes\n", n.ID, n.Path)
	}
}

// cmdNotices: foxsync notices [--dismiss <id>|--all]
func cmdNotices(st *state.State, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("notices", flag.ContinueOnError)
	dismiss := fs.String("dismiss", "", "close one notice and keep the local profile as a normal profile")
	all := fs.Bool("all", false, "close every notice")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return usageErr("usage: foxsync notices [--dismiss <id>|--all]")
	}
	switch {
	case *dismiss != "":
		ok, err := st.DismissNotice(*dismiss)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no such notice %q", *dismiss)
		}
		fmt.Fprintf(out, "notice %s closed; the local profile stays as a normal profile that does not sync\n", *dismiss)
	case *all:
		for _, n := range st.Notices() {
			if _, err := st.DismissNotice(n.ID); err != nil {
				return err
			}
		}
		fmt.Fprintln(out, "all notices closed")
	default:
		if len(st.Notices()) == 0 {
			fmt.Fprintln(out, "no notices")
			return nil
		}
		printNotices(out, st)
	}
	return nil
}

// printAutoUpdate prints the effective "install updates automatically" with its source, the two settings it comes
// from, and a waiting update when there is one (shared by `foxsync settings` and `foxsync status`).
func printAutoUpdate(out io.Writer, st *state.State, policyAllows bool) {
	a := st.EffectiveAutoUpdate(policyAllows)
	fmt.Fprintf(out, "install updates automatically:   %s  (%s)\n", yn(a.On), a.Source)
	acct := "not set (default on)"
	if a.Account != nil {
		acct = map[bool]string{true: "on", false: "off"}[*a.Account]
	}
	fmt.Fprintf(out, "  account setting:               %s\n", acct)
	dev := map[string]string{state.DeviceAccount: "use the account setting", state.DeviceAlways: "always", state.DeviceNever: "never"}[a.Device]
	fmt.Fprintf(out, "  this computer:                 %s\n", dev)
	printPendingUpdate(out, st)
}

// printChannel prints the update channel this computer was told, with who decided it (the server's channel
// or, for testing, the administrator's choice for this account).
func printChannel(out io.Writer, st *state.State) {
	fmt.Fprintf(out, "update channel:                  %s\n", st.ChannelText())
}

// channelLine is the channel in one phrase for the update output, with the lock when the server announced one.
func channelLine(st *state.State) string { return st.ChannelText() }

// printPendingUpdate says so when the daemon found a newer release that is not installed.
func printPendingUpdate(out io.Writer, st *state.State) {
	if p := st.LoadPendingUpdate(version); p != nil {
		fmt.Fprintf(out, "update available:                %s (installed %s): run foxsync update\n", p.Version, version)
	}
}

// printUsage prints the account's storage and daily-sync use, and the reason syncing is paused when the daemon was
// refused by a quota. Best effort: no line when the server is unreachable or too old to send it.
func printUsage(ctx context.Context, e *engine.Engine, st *state.State, out io.Writer) {
	if n := st.QuotaNote(time.Now(), 25*time.Hour); n != nil {
		if n.Quota == "agent_too_old" {
			fmt.Fprintf(out, "UPDATE NEEDED: %s Run: foxsync update\n", textsafe.Clean(n.Message))
		} else {
			fmt.Fprintf(out, "PAUSED BY A LIMIT: %s\n", textsafe.Clean(n.Message))
		}
	}
	octx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := e.API.Overview(octx)
	if err != nil {
		return
	}
	if u := api.UsageOf(raw); u != nil {
		fmt.Fprintln(out, u.Line())
		if u.Retention != nil {
			fmt.Fprintln(out, u.Retention.Line(u.StorageLimit))
		}
	}
}

// cmdTrash: foxsync trash list | restore | purge (the same engine calls as the GUI's Trash section).
func cmdTrash(ctx context.Context, e *engine.Engine, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	sub := args[0]
	fs := flag.NewFlagSet("trash "+sub, flag.ContinueOnError)
	yes := fs.Bool("yes", false, "purge: really delete, without asking")
	all := fs.Bool("all", false, "purge: everything in the trash")
	pos, err := parse(fs, args[1:])
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		ts, err := e.ListTrash()
		if err != nil {
			return err
		}
		if len(ts) == 0 {
			fmt.Fprintln(out, "the trash is empty")
		}
		for _, t := range ts {
			fmt.Fprintf(out, "%-45s %-8s %q\n", t.Entry, t.Family, t.Name)
		}
		return nil
	case "restore":
		if len(pos) != 1 {
			return usageErr("usage: foxsync trash restore <entry-or-name>  (see: foxsync trash list)")
		}
		r, err := e.RestoreTrash(ctx, pos[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "restored %s profile %q to %s (registered again)\n", r.Family, r.Name, r.Path)
		switch {
		case r.Relinked:
			fmt.Fprintf(out, "  synced with %q again (merge: nothing local or remote is lost)\n", r.Synced)
		case r.LinkNote != "":
			fmt.Fprintf(out, "  %s\n", r.LinkNote)
		}
		return nil
	case "purge":
		if (len(pos) == 1) == *all || len(pos) > 1 {
			return usageErr("usage: foxsync trash purge <entry-or-name> | --all  [--yes]")
		}
		what := "everything in the trash"
		if !*all {
			t, err := e.SelectTrash(pos[0])
			if err != nil {
				return err
			}
			what = fmt.Sprintf("%s (%q)", t.Entry, t.Name)
		}
		if !*yes {
			f, ok := in.(*os.File)
			if !ok || !isTTY(f) {
				return usageErr("this deletes %s for good; add --yes to do it", what)
			}
			fmt.Fprintf(out, "Delete %s for good? Type yes: ", what)
			var ans string
			_, _ = fmt.Fscanln(in, &ans)
			if strings.TrimSpace(ans) != "yes" {
				return errors.New("not confirmed; nothing was deleted")
			}
		}
		if *all {
			done, n, err := e.PurgeAllTrash()
			for _, t := range done {
				fmt.Fprintf(out, "deleted %s\n", t.Entry)
			}
			fmt.Fprintf(out, "%d trashed folder(s) deleted, %d bytes freed\n", len(done), n)
			return err
		}
		t, n, err := e.PurgeTrashEntry(pos[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "deleted %s (%q), %d bytes freed\n", t.Entry, t.Name, n)
		return nil
	}
	return usageErr("usage: foxsync trash list | restore <entry-or-name> | purge <entry-or-name>|--all [--yes]")
}

// regDesc names where a new profile is listed: profiles.ini of a Firefox-family root, Local State of a Chromium one.
func regDesc(browser, root string) string {
	if discover.IsChromium(browser) {
		return "listed in " + root + "/Local State"
	}
	return "registered in " + root + "/profiles.ini"
}
