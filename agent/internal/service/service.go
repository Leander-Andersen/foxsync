// Package service installs the background agent: a systemd --user unit when systemd --user is
// usable, else a user crontab entry, else an XDG autostart .desktop file. Everything is
// idempotent and per-user (no root).
package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
)

const (
	Systemd   = "systemd"
	Cron      = "cron"
	Autostart = "autostart"

	cronBegin = "# BEGIN foxsync (managed by foxsync install-service)"
	cronEnd   = "# END foxsync"
)

type Options struct {
	Method string // "" = auto
	DryRun bool
}

type Result struct {
	Method string
	Detail []string
}

func unitPath(env paths.Env) string {
	return filepath.Join(env.XDGConfig, "systemd", "user", "foxsync.service")
}
func desktopPath(env paths.Env) string {
	return filepath.Join(env.XDGConfig, "autostart", "foxsync.desktop")
}

func realSystem() bool { return os.Getenv("FOXSYNC_HOME") == "" }

func run(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	platform.NoWindow(cmd) // schtasks from the tray or the GUI server: no console window flashing
	return cmd.CombinedOutput()
}

func systemdUsable() bool {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false
	}
	_, err := run("systemctl", "--user", "show-environment")
	return err == nil
}

func cronUsable() bool {
	if _, err := exec.LookPath("crontab"); err != nil {
		return false
	}
	_, err := run("crontab", "-l")
	if err == nil {
		return true
	}
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 1 // "no crontab for user"
}

// readCrontab is the user's table, from stdout alone: what crontab says on stderr is no job. It is "" only when crontab
// says there is none. After any other failure nothing may be written, or every other job would be gone.
func readCrontab() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "crontab", "-l")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	err := cmd.Run()
	if err == nil {
		return out.String(), nil
	}
	var ee *exec.ExitError
	msg := strings.TrimSpace(said.String())
	// cron says "no crontab for alice", BusyBox "can't open 'alice': No such file or directory"
	none := strings.Contains(msg, "no crontab for ") || strings.Contains(msg, "can't open ") && strings.HasSuffix(msg, ": No such file or directory")
	if ctx.Err() == nil && errors.As(err, &ee) && none {
		return "", nil
	}
	return "", fmt.Errorf("the crontab could not be read, so it was not changed: %v: %s", err, msg)
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func checkExe(exe string) error {
	if !filepath.IsAbs(exe) || strings.ContainsAny(exe, "\n\r\x00") {
		return fmt.Errorf("unsuitable executable path %q", exe)
	}
	return nil
}

func UnitText(exe string) string {
	q := strings.ReplaceAll(exe, "%", "%%")
	return fmt.Sprintf(`[Unit]
Description=foxsync profile sync agent
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
ExecStart="%s" daemon
Restart=on-failure
RestartSec=30
NoNewPrivileges=true

[Install]
WantedBy=default.target
`, q)
}

func DesktopText(exe string) string {
	q := strings.NewReplacer(`\`, `\\\\`, `"`, `\"`, "`", "\\`", "$", `\$`).Replace(exe)
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=foxsync
Comment=Firefox/Waterfox profile sync agent
Exec="%s" daemon
Terminal=false
X-GNOME-Autostart-enabled=true
`, q)
}

func CronBlock(exe string) string {
	return fmt.Sprintf("%s\n@reboot %s daemon >/dev/null 2>&1\n*/30 * * * * %s daemon >/dev/null 2>&1\n%s\n", cronBegin, shQuote(exe), shQuote(exe), cronEnd)
}

// stripBlock removes a previous managed block.
func stripBlock(tab string) string {
	var out []string
	skip := false
	for _, l := range strings.Split(tab, "\n") {
		switch {
		case l == cronBegin:
			skip = true
		case l == cronEnd:
			skip = false
		case !skip:
			out = append(out, l)
		}
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

func Install(env paths.Env, exe string, o Options) (*Result, error) {
	if err := checkExe(exe); err != nil {
		return nil, err
	}
	method := o.Method
	if method == "" {
		switch {
		case runtime.GOOS == "windows":
			method = Task
		case realSystem() && systemdUsable():
			method = Systemd
		case realSystem() && cronUsable():
			method = Cron
		default:
			method = Autostart
		}
	}
	res := &Result{Method: method}
	// Windows: another method replaces what was there, and the program that the old one started is stopped
	if prev := InstalledMethod(env); goos == "windows" && prev != "" && prev != method && !o.DryRun {
		done, err := removeAll(env, false)
		if err == nil {
			var stopped bool
			if stopped, err = StopBackground(env, exe); stopped {
				done = append(done, "stopped the background sync")
			}
		}
		if err != nil {
			return nil, err
		}
		res.Detail = append(res.Detail, done...)
	}
	switch method {
	case Systemd:
		p := unitPath(env)
		res.Detail = append(res.Detail, "unit: "+p)
		if o.DryRun {
			res.Detail = append(res.Detail, "(dry run) would write the unit and run: systemctl --user daemon-reload; systemctl --user enable --now foxsync.service")
			return res, nil
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		if err := fsutil.WriteFileAtomic(p, []byte(UnitText(exe)), 0o644); err != nil {
			return nil, err
		}
		if !realSystem() {
			res.Detail = append(res.Detail, "FOXSYNC_HOME is set: unit written but systemctl not invoked")
			return res, nil
		}
		for _, args := range [][]string{{"--user", "daemon-reload"}, {"--user", "enable", "--now", "foxsync.service"}} {
			if out, err := run("systemctl", args...); err != nil {
				return nil, fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
			}
		}
		res.Detail = append(res.Detail, "enabled and started foxsync.service")
	case Cron:
		block := CronBlock(exe)
		if o.DryRun {
			res.Detail = append(res.Detail, "(dry run) would add to the user crontab:\n"+block)
			return res, nil
		}
		cur, err := readCrontab()
		if err != nil {
			return nil, err
		}
		next := stripBlock(cur)
		if next != "" {
			next += "\n"
		}
		next += block
		if next == cur {
			res.Detail = append(res.Detail, "crontab already up to date")
			return res, nil
		}
		cmd := exec.Command("crontab", "-")
		cmd.Stdin = strings.NewReader(next)
		if b, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("crontab: %v: %s", err, bytes.TrimSpace(b))
		}
		res.Detail = append(res.Detail, "crontab entries installed (@reboot + 30 minute watchdog)")
	case Task:
		res.Detail = append(res.Detail, "scheduled task: "+TaskName()+" (starts at logon, this user only)")
		if o.DryRun {
			res.Detail = append(res.Detail, "(dry run) would register the task with schtasks /Create /XML and run it")
			return res, nil
		}
		if err := registerTask(env, exe); err != nil {
			return nil, err
		}
		if !realSystem() {
			res.Detail = append(res.Detail, "FOXSYNC_HOME is set: task definition written but Task Scheduler not invoked")
			return res, nil
		}
		if err := removeLegacyTask(); err != nil {
			res.Detail = append(res.Detail, "the old task "+legacyTaskName+" could not be removed yet ("+err.Error()+")")
		}
		if err := startTask(); err != nil {
			res.Detail = append(res.Detail, "registered; could not start it now ("+err.Error()+"); it starts at your next sign-in")
		} else if !waitRunning(env) {
			// schtasks reports success although nothing runs when the user is not signed in at the desktop
			res.Detail = append(res.Detail, "registered the task; the background sync is not running yet: it starts at your next sign-in")
		} else {
			res.Detail = append(res.Detail, "registered and started the task")
		}
	case Autostart:
		p := desktopPath(env)
		res.Detail = append(res.Detail, "autostart entry: "+p)
		if o.DryRun {
			return res, nil
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		if err := fsutil.WriteFileAtomic(p, []byte(DesktopText(exe)), 0o644); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown method %q (%s)", method, Methods())
	}
	return res, nil
}

// Methods is what --method accepts, as the user of this system is told.
func Methods() string {
	if goos == "windows" {
		return "task"
	}
	return "systemd|cron|autostart|task"
}

// Uninstall removes whatever Install may have created. On Windows it also stops the running background sync (on Linux
// the user service stops with its unit).
func Uninstall(env paths.Env, o Options) ([]string, error) {
	done, err := removeAll(env, o.DryRun)
	if err != nil || goos != "windows" {
		return done, err
	}
	if o.DryRun {
		if running(env) {
			done = append(done, "would stop the background sync")
		}
		return done, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return done, err
	}
	stopped, err := StopBackground(env, exe)
	if stopped {
		done = append(done, "stopped the background sync")
	}
	return done, err
}

// removeAll removes the entries that start foxsync.
func removeAll(env paths.Env, dry bool) ([]string, error) {
	o := Options{DryRun: dry}
	var done []string
	if p := unitPath(env); fileExists(p) {
		if realSystem() && !o.DryRun {
			_, _ = run("systemctl", "--user", "disable", "--now", "foxsync.service")
		}
		if !o.DryRun {
			if err := os.Remove(p); err != nil {
				return done, err
			}
			if realSystem() {
				_, _ = run("systemctl", "--user", "daemon-reload")
			}
		}
		done = append(done, "removed "+p)
	}
	if d, err := removeTask(env, o.DryRun); err != nil {
		return done, err
	} else {
		done = append(done, d...)
	}
	if p := desktopPath(env); fileExists(p) {
		if !o.DryRun {
			if err := os.Remove(p); err != nil {
				return done, err
			}
		}
		done = append(done, "removed "+p)
	}
	if realSystem() && cronUsable() {
		cur, err := readCrontab()
		if err != nil {
			return done, err
		}
		if strings.Contains(cur, cronBegin) {
			if !o.DryRun {
				next := stripBlock(cur)
				if next != "" {
					next += "\n"
				}
				cmd := exec.Command("crontab", "-")
				cmd.Stdin = strings.NewReader(next)
				if b, err := cmd.CombinedOutput(); err != nil {
					return done, fmt.Errorf("crontab: %v: %s", err, bytes.TrimSpace(b))
				}
			}
			done = append(done, "removed crontab entries")
		}
	}
	return done, nil
}

func fileExists(p string) bool { _, err := os.Lstat(p); return err == nil }

// RestartManaged restarts the systemd --user unit when that is how foxsync was installed and the
// unit is running (used after a self-update). It does not wait: the caller may be the daemon the
// unit runs. Returns false when it is not a systemd install (the caller re-execs instead). Never
// touches systemd under FOXSYNC_HOME (tests, second-machine simulations).
func RestartManaged(env paths.Env) (bool, error) {
	if !realSystem() {
		return false, nil
	}
	if _, err := os.Stat(unitPath(env)); err != nil || !systemdUsable() {
		return false, nil
	}
	if _, err := run("systemctl", "--user", "is-active", "--quiet", "foxsync.service"); err != nil {
		return false, nil
	}
	if out, err := run("systemctl", "--user", "restart", "--no-block", "foxsync.service"); err != nil && !stoppedWithUs(err) {
		return false, fmt.Errorf("systemctl restart: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return true, nil
}

// stoppedWithUs: the systemctl that asked for the restart was ended by a signal. It belongs to the unit when the
// background sync itself asks, so systemd stops it too, sometimes before it has reported back: the restart was accepted.
// Read as a failure it would make the daemon replace itself while systemd waits for it to end, for 90 seconds.
func stoppedWithUs(err error) bool {
	var e *exec.ExitError
	return errors.As(err, &e) && !e.Exited()
}
