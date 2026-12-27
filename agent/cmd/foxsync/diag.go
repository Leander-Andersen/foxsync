package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/diag"
	"foxsync/internal/state"
)

// The command line of the diagnostics module (DESIGN section 101).

const diagWhat = `Sent when something fails or is slow, and when both sides changed the same thing (a conflict), and nothing else:
the time, the foxsync version, Windows or Linux with its version number and processor type, the browser family,
which step it was, an error code from a fixed list, for a conflict what kind of thing it was (bookmark, setting,
extension and so on), how often or how many, how long it took, rounded numbers of files and bytes, the memory
foxsync used, and a random number that only keeps one report from being counted twice. Never error messages,
profile or file names, folders, addresses, sites or keys. The administrator of your foxsync server sees it, with the
name of the computer and of your account. The server deletes it after 14 days.`

func diagClient(st *state.State) (*api.Client, error) {
	cfg, err := st.LoadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Server == "" || cfg.DeviceID == "" {
		return nil, errors.New("this computer is not connected; run: foxsync enroll --server <origin>")
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return nil, err
	}
	return api.New(base, st.RefreshStoreFor(cfg.Server)), nil
}

func cmdDiagnostics(ctx context.Context, st *state.State, args []string, out io.Writer) error {
	verb := ""
	if len(args) == 1 {
		verb = args[0]
	}
	if len(args) > 1 || (verb != "" && verb != "on" && verb != "off" && verb != "show") {
		return usageErr("usage: foxsync diagnostics [on|off|show]")
	}
	c, err := diagClient(st)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r := diag.For(st)
	var s diag.Status
	switch verb {
	case "on", "off":
		s, err = r.Choose(ctx, c, verb == "on")
	default:
		s, err = r.Refresh(ctx, c)
	}
	if verb == "show" {
		if err != nil {
			fmt.Fprintln(out, "The server cannot be reached; showing what this computer has.")
		}
		fmt.Fprintln(out, diagWhat)
		if len(s.Sent) == 0 {
			fmt.Fprintln(out, "\nNothing has been sent from this computer.")
			return nil
		}
		fmt.Fprintf(out, "\nThe last %d events, exactly as they were sent:\n", len(s.Sent))
		for _, e := range s.Sent {
			fmt.Fprintln(out, string(e))
		}
		return nil
	}
	if err != nil {
		return err
	}
	switch {
	case !s.Available:
		fmt.Fprintln(out, "This server has no diagnostics. Nothing is sent.")
		return nil
	case !s.ServerOn:
		fmt.Fprintln(out, "Diagnostics are switched off for the whole server by its administrator. Nothing is sent.")
	case s.Choice == diag.Yes:
		fmt.Fprintln(out, "Diagnostics: on for your account. Turn off with: foxsync diagnostics off")
	case s.Choice == diag.No:
		fmt.Fprintln(out, "Diagnostics: off for your account. Nothing is sent.")
	default:
		fmt.Fprintln(out, "Diagnostics: not answered yet, so nothing is sent. Answer with: foxsync diagnostics on (or off)")
	}
	fmt.Fprintln(out, "What is sent: foxsync diagnostics show")
	return nil
}

// How long the server gets for one request of the question; the person gets as long as they like.
var diagLimit = 20 * time.Second

// diagAsk asks during a setup on a terminal, once the computer is connected. Nothing is preselected. The error is
// only the person's Ctrl+C: nothing about diagnostics fails a setup.
func diagAsk(ctx context.Context, st *state.State, in io.Reader, out io.Writer) error {
	c, err := diagClient(st)
	if err != nil {
		return nil
	}
	return diagQuestion(ctx, diag.For(st), c, in, out)
}

func diagQuestion(ctx context.Context, r *diag.Recorder, c diag.Transport, in io.Reader, out io.Writer) error {
	rctx, cancel := context.WithTimeout(ctx, diagLimit)
	s, err := r.Refresh(rctx, c)
	cancel()
	if err != nil || !s.Available || !s.ServerOn || s.Choice != "" {
		return ctx.Err()
	}
	fmt.Fprintf(out, "\nSend diagnostics to the administrator of your server when something fails? One answer for your whole account.\n%s\n\n  [1] Send diagnostics\n  [2] Don't send\nType 1 or 2: ", diagWhat)
	line := make(chan string, 1)
	go func() { // a read cannot be interrupted: it is left behind on Ctrl+C, and the program ends
		// byte by byte: the rest of the input stays for whatever reads next
		var l []byte
		for b := make([]byte, 1); len(l) < 100; {
			if n, err := in.Read(b); n == 0 || err != nil || b[0] == '\n' {
				break
			}
			l = append(l, b[0])
		}
		line <- strings.TrimSpace(string(l))
	}()
	var a string
	select {
	case <-ctx.Done():
		fmt.Fprintln(out)
		return ctx.Err()
	case a = <-line:
	}
	switch a {
	case "1", "2":
		cctx, cancel := context.WithTimeout(ctx, diagLimit)
		defer cancel()
		if _, err := r.Choose(cctx, c, a == "1"); err != nil {
			fmt.Fprintln(out, "The answer could not be saved. Set it later with: foxsync diagnostics on (or off)")
		}
	default:
		fmt.Fprintln(out, "Not answered; nothing is sent. Set it later with: foxsync diagnostics on (or off)")
	}
	return ctx.Err()
}

// diagUpdated records a failed update or update check that a person started (the background sync records its own).
func diagUpdated(st *state.State, args []string, err error) error {
	var usage *exitError
	if err != nil && !errors.As(err, &usage) && !errors.Is(err, context.Canceled) {
		step := diag.StepUpdateInstall
		if slices.ContainsFunc(args, func(a string) bool {
			return strings.TrimLeft(a, "-") == "check" || strings.TrimLeft(a, "-") == "check=true"
		}) {
			step = diag.StepUpdateCheck
		}
		diag.For(st).Record(diag.Obs{Step: step, Code: diag.Classify(err)})
	}
	return err
}
