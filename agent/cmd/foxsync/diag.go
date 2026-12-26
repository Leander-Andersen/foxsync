package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/diag"
	"foxsync/internal/state"
)

// The command line of the diagnostics module (DESIGN section 101).

const diagWhat = `Sent, and nothing else: the time, the foxsync version, Windows or Linux with its version number and processor type,
the browser family, which step failed or was slow, an error code from a fixed list, how often, how long it took,
rounded numbers of files and bytes, and the memory foxsync used. Never error messages, names, paths, addresses,
sites or keys. The server keeps it for 14 days.`

func diagClient(st *state.State) (*api.Client, error) {
	cfg, err := st.LoadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Server == "" || cfg.DeviceID == "" {
		return nil, errors.New("this device is not enrolled; run: foxsync enroll --server <origin>")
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

// diagAsk asks during a setup on a terminal, once the computer is connected. Nothing is preselected.
func diagAsk(ctx context.Context, st *state.State, in io.Reader, out io.Writer) {
	c, err := diagClient(st)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r := diag.For(st)
	s, err := r.Refresh(ctx, c)
	if err != nil || !s.Available || !s.ServerOn || s.Choice != "" {
		return
	}
	fmt.Fprintf(out, "\nSend diagnostics to the administrator of your server when something fails? One answer for your whole account.\n%s\n\n  [1] Send diagnostics\n  [2] Don't send\nType 1 or 2: ", diagWhat)
	// byte by byte: the rest of the input stays for whatever reads next
	var l []byte
	for b := make([]byte, 1); len(l) < 100; {
		if n, err := in.Read(b); n == 0 || err != nil || b[0] == '\n' {
			break
		}
		l = append(l, b[0])
	}
	switch a := strings.TrimSpace(string(l)); a {
	case "1", "2":
		if _, err := r.Choose(ctx, c, a == "1"); err != nil {
			fmt.Fprintln(out, "The answer could not be saved. Set it later with: foxsync diagnostics on (or off)")
		}
	default:
		fmt.Fprintln(out, "Not answered; nothing is sent. Set it later with: foxsync diagnostics on (or off)")
	}
}

// diagUpdated records a failed update that a person started (the background sync records its own).
func diagUpdated(st *state.State, err error) error {
	var usage *exitError
	if err != nil && !errors.As(err, &usage) && !errors.Is(err, context.Canceled) {
		diag.For(st).Record(diag.Obs{Step: diag.StepUpdateInstall, Code: diag.Classify(err)})
	}
	return err
}
