package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"foxsync/internal/localui"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

var (
	actionOnce sync.Once
	actionOK   bool
)

// notifySendActions says whether notify-send can attach a clickable action (libnotify 0.7.10 and later).
func notifySendActions(p string) bool {
	actionOnce.Do(func() {
		out, _ := exec.Command(p, "--help").CombinedOutput()
		actionOK = bytes.Contains(out, []byte("--action"))
	})
	return actionOK
}

// daemonNotifyAt shows a desktop notification whose "Open foxsync" action opens the GUI on route (the same
// one-time-code address and go= route the tray's menu entries use). Without notify-send it does nothing; without
// action support it is a plain notification whose text says where to go.
func daemonNotifyAt(st *state.State) func(summary, body, route string) {
	return func(summary, body, route string) {
		p, err := exec.LookPath("notify-send")
		if err != nil {
			return
		}
		sm, bd := textsafe.Markup(summary), textsafe.Markup(body)
		if !notifySendActions(p) {
			_ = exec.Command(p, "-a", "foxsync", "--", sm, bd).Start()
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			out, err := exec.CommandContext(ctx, p, "-a", "foxsync", "-A", "open=Open foxsync", "-t", "20000", "--wait", "--", sm, bd).Output()
			if err != nil || strings.TrimSpace(string(out)) != "open" {
				return
			}
			exe, err := os.Executable()
			if err != nil {
				return
			}
			octx, ocancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer ocancel()
			if _, err := localui.EnsureServer(octx, st, exe); err != nil {
				return
			}
			if u, err := localui.LaunchURL(octx, st, route); err == nil {
				localui.OpenBrowser(u)
			}
		}()
	}
}
