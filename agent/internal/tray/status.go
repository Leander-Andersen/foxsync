// Package tray is the foxsync status icon: a StatusNotifierItem with a dbusmenu (what KDE Plasma, and
// GNOME with the AppIndicator extension, show in the system tray), written in pure Go over D-Bus with
// fyne.io/systray's Linux backend, so the agent stays a static CGO_ENABLED=0 binary.
//
// The tray is its own process (`foxsync tray`, started by an XDG autostart entry), not part of the
// daemon: the daemon is a systemd --user service that may not see the graphical session, and a tray
// crash or "Quit tray" must never stop syncing. It talks to the rest of foxsync only through files the
// other processes also use (config, daemon.lock, daemon.log, the pause marker, the GUI session file) and
// by running the same CLI commands (`foxsync sync`, `foxsync gui`) - no extra port, no extra socket.
package tray

import (
	"errors"
	"slices"
	"strings"
	"time"

	"foxsync/internal/engine"
	"foxsync/internal/health"
	"foxsync/internal/service"
	"foxsync/internal/state"
)

// Kinds, also the icon names.
const (
	KindOK        = "ok"
	KindSyncing   = "syncing"
	KindAttention = "attention"
	KindPaused    = "paused"
	KindSetup     = "setup"
)

type Status struct {
	Kind string
	Line string
}

// attentionWindow: a warning or error in the daemon log newer than this puts the icon in "attention".
const attentionWindow = 10 * time.Minute

// Compute derives the tray state from on-disk facts. syncing / lastFailed come from the tray's own
// "Sync now" runs.
func Compute(st *state.State, now time.Time, syncing, lastFailed bool) Status {
	if stage, err := engine.SetupStage(st); err == nil && stage != "" {
		return Status{KindSetup, "Finish setting up foxsync"}
	}
	if st.Rejected() {
		return Status{KindAttention, "This computer was removed from the account: open foxsync to connect it again"}
	}
	if st.UserPaused() {
		return Status{KindPaused, "Syncing is paused"}
	}
	if st.AccountPaused() {
		return Status{KindPaused, "Syncing is paused for the whole account"}
	}
	if syncing {
		return Status{KindSyncing, "Syncing…"}
	}
	if len(st.Notices()) > 0 {
		return Status{KindAttention, "Needs attention: a synced profile was deleted"}
	}
	if cfg, err := st.LoadConfig(); err == nil {
		for _, m := range cfg.Mappings {
			if m.FirstTransfer != "" { // linked to a synced profile that has data; the daemon joins it once the browser is closed
				return Status{KindAttention, "Waiting for " + browserLabel(m.Family) + " to close to join a synced profile"}
			}
		}
	}
	if unlock, err := st.TryLock("daemon.lock"); err == nil {
		unlock() // nobody holds it: the background sync is not running
		// the person's own doing gets the grey mark, not the red one
		if service.OptOut(st.Env, "service") {
			return Status{KindPaused, "Background sync is off: this computer does not sync by itself"}
		}
		return Status{KindAttention, "Needs attention: background sync is not running"}
	} else if !errors.Is(err, state.ErrLocked) {
		return Status{KindAttention, "Needs attention"}
	}
	if len(st.PendingKeys(now, waitingMaxAge)) > 0 {
		return Status{KindAttention, "Needs attention: an unconfirmed key was offered by the server"}
	}
	if n := st.QuotaNote(now, quotaMaxAge); n != nil {
		return Status{KindAttention, "Syncing paused: " + cleanLine(n.Message)}
	}
	if len(Waiting(st, now)) > 0 {
		return Status{KindAttention, "A new computer is waiting for your key"}
	}
	if lastFailed {
		return Status{KindAttention, "Needs attention: the last sync did not finish"}
	}
	if recentProblem(st.TailLog(60), now) {
		return Status{KindAttention, "Needs attention: open foxsync for details"}
	}
	if t := st.Time("sync", "device"); t > 0 {
		return Status{KindOK, "Synced " + time.UnixMilli(t).Format("15:04")}
	}
	// never "in sync" before anything was synced
	if cfg, err := st.LoadConfig(); err == nil && len(cfg.Mappings) > 0 {
		return Status{KindOK, "Waiting for the first sync"}
	}
	return Status{KindOK, "No profile on this computer is synced yet"}
}

// withHealth puts the health check over the state computed from the files: a broken computer is said first, and nothing
// is ok while anything needs attention.
func withHealth(s Status, rep health.Report) Status {
	// switched off by the person: Compute said it already, calmly
	rep.Problems = slices.DeleteFunc(slices.Clone(rep.Problems), func(p health.Problem) bool { return p.Why == health.SwitchedOff })
	if len(rep.Problems) == 0 || s.Kind == KindAttention && rep.Level != health.Broken {
		return s
	}
	return Status{KindAttention, "Needs attention: " + cleanLine(rep.Problems[0].Text)}
}

func browserLabel(family string) string {
	if family == "waterfox" {
		return "Waterfox"
	}
	return "Firefox"
}

// quotaMaxAge: the daemon removes the quota note after the next successful sync; one that nobody removed for a day
// and an hour (the daemon stopped) no longer counts.
const quotaMaxAge = 25 * time.Hour

// cleanLine drops control characters from text read from a file before it goes into a menu.
func cleanLine(t string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, t))
}

// waitingMaxAge: the daemon refreshes the "computers waiting for a key" note about once a minute; an older note
// means the daemon stopped, so it no longer counts.
const waitingMaxAge = 5 * time.Minute

// Waiting lists the other computers of the account that wait for a key this computer can share, as the daemon last
// saw them. Names are cleaned for display in a menu and a notification.
func Waiting(st *state.State, now time.Time) []state.WaitingDevice {
	var out []state.WaitingDevice
	for _, d := range st.WaitingDevices(now, waitingMaxAge) {
		d.Name = CleanName(d.Name)
		out = append(out, d)
	}
	return out
}

// CleanName makes a device name safe for a menu title: no control characters, at most 40 characters.
func CleanName(n string) string {
	var sb strings.Builder
	for _, r := range n {
		if r < 0x20 || r == 0x7f {
			continue
		}
		sb.WriteRune(r)
	}
	out := strings.TrimSpace(sb.String())
	if r := []rune(out); len(r) > 40 {
		out = string(r[:40]) + "…"
	}
	if out == "" {
		out = "another computer"
	}
	return out
}

// recentProblem looks for error lines, and warnings about a failure or skipped profile, in the last
// attentionWindow of the daemon log.
func recentProblem(lines []string, now time.Time) bool {
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		ts := field(l, "ts")
		t, err := time.Parse(time.RFC3339, ts)
		if err != nil {
			continue
		}
		if now.Sub(t) > attentionWindow {
			return false // older lines only
		}
		switch field(l, "level") {
		case "error":
			return true
		case "warn":
			msg := field(l, "msg")
			if strings.Contains(msg, "failed") || strings.Contains(msg, "skipped") || strings.Contains(msg, "never synced") {
				return true
			}
		}
	}
	return false
}

// field reads key=value (value plain or double-quoted) from a daemon log line.
func field(line, key string) string {
	k := " " + key + "="
	i := strings.Index(" "+line, k)
	if i < 0 {
		return ""
	}
	rest := (" " + line)[i+len(k):]
	if strings.HasPrefix(rest, `"`) {
		for j := 1; j < len(rest); j++ {
			if rest[j] == '\\' {
				j++
				continue
			}
			if rest[j] == '"' {
				return strings.ReplaceAll(rest[1:j], `\"`, `"`)
			}
		}
		return rest[1:]
	}
	if j := strings.IndexByte(rest, ' '); j >= 0 {
		return rest[:j]
	}
	return rest
}
