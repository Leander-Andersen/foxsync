package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/engine"
	"foxsync/internal/localui"
	"foxsync/internal/state"
)

// The privacy notice and a person's own data on the command line (DESIGN section 113).

// privacyServer is the part of the API these commands use.
type privacyServer interface {
	Privacy(context.Context) (*api.Privacy, error)
	PrivacySeen(context.Context, int) (*api.Privacy, error)
}

func cmdPrivacy(ctx context.Context, st *state.State, args []string, out io.Writer) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "read" {
		return usageErr("usage: foxsync privacy [read]")
	}
	c, err := diagClient(st)
	if err != nil {
		return err
	}
	return privacyShow(ctx, c, len(args) == 1, out)
}

func privacyShow(ctx context.Context, c privacyServer, read bool, out io.Writer) error {
	p, err := c.Privacy(ctx)
	if err != nil {
		return err
	}
	if read && p.Due() {
		if p, err = c.PrivacySeen(ctx, p.Version); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "What this server stores about you, and your rights: %s\n", p.URL)
	switch {
	case p.Due():
		fmt.Fprintln(out, "You have not said that you have read it. When you have: foxsync privacy read")
	case p.SeenAt != nil:
		fmt.Fprintf(out, "You said you have read it on %s.\n", time.UnixMilli(*p.SeenAt).Format("2006-01-02"))
	}
	fmt.Fprintln(out, "Everything held about your account, as a file: foxsync export")
	return nil
}

// privacyAsk shows the notice during a setup on a terminal. It asks only that it was read, not for consent, and
// nothing depends on the answer. The error is only the person's Ctrl+C.
func privacyAsk(ctx context.Context, st *state.State, in io.Reader, out io.Writer) error {
	c, err := diagClient(st)
	if err != nil {
		return nil
	}
	return privacyQuestion(ctx, c, in, out)
}

func privacyQuestion(ctx context.Context, c privacyServer, in io.Reader, out io.Writer) error {
	rctx, cancel := context.WithTimeout(ctx, diagLimit)
	p, err := c.Privacy(rctx)
	cancel()
	if err != nil || !p.Due() {
		return ctx.Err()
	}
	fmt.Fprintf(out, "\nWhat this server stores about you, and your rights:\n  %s\nType y once you have read it, or press Enter to do that later: ", p.URL)
	line := make(chan string, 1)
	go func() { // as in diagQuestion: byte by byte, and left behind on Ctrl+C
		var l []byte
		for b := make([]byte, 1); len(l) < 100; {
			if n, err := in.Read(b); n == 0 || err != nil || b[0] == '\n' {
				break
			}
			l = append(l, b[0])
		}
		line <- strings.TrimSpace(string(l))
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case a := <-line:
		if !strings.EqualFold(a, "y") {
			fmt.Fprintln(out, "Later: foxsync privacy read")
			return nil
		}
	}
	rctx, cancel = context.WithTimeout(ctx, diagLimit)
	defer cancel()
	if _, err := c.PrivacySeen(rctx, p.Version); err != nil {
		fmt.Fprintln(out, "That could not be saved now. Later: foxsync privacy read")
	}
	return ctx.Err()
}

func cmdExport(ctx context.Context, st *state.State, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	to := fs.String("out", "foxsync-my-data.json", "file to write")
	if pos, err := parse(fs, args); err != nil {
		return err
	} else if len(pos) > 0 {
		return usageErr("usage: foxsync export [--out <file>]")
	}
	c, err := diagClient(st)
	if err != nil {
		return err
	}
	data, err := c.Export(ctx)
	if err != nil {
		return err
	}
	if err := writeNewFile(*to, data); err != nil {
		return err
	}
	fmt.Fprintf(out, "Saved %s: everything the server holds about your account. What you sync is not in it; the server cannot read that.\n", *to)
	return nil
}

// writeNewFile writes a file only the person can read, and never over one that is there.
func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s is already there: name another file with --out", path)
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// accountDeletionServer is what "foxsync account delete" asks.
type accountDeletionServer interface {
	OwnDeletionAllowed(context.Context) (bool, error)
}

// accountDelete never deletes anything: this computer's login is not enough for that (a stolen computer must not be
// able to erase the account). Where the server allows it, the person is sent to the website, where they sign in.
func accountDelete(ctx context.Context, c accountDeletionServer, server string, open func(string), out io.Writer) error {
	allowed, err := c.OwnDeletionAllowed(ctx)
	if err != nil {
		return err
	}
	if !allowed {
		fmt.Fprintln(out, "This server does not let people delete their own account. Ask an administrator, or the contact named in the privacy notice (foxsync privacy).")
		return nil
	}
	url := strings.TrimRight(server, "/") + "/app/#/settings"
	fmt.Fprintf(out, "Deleting your account is done on the website, where you sign in: %s\nSettings, \"Your data\". Nothing has been deleted.\n", url)
	open(url)
	return nil
}

func cmdAccount(ctx context.Context, st *state.State, args []string, out io.Writer) error {
	if len(args) != 1 || args[0] != "delete" {
		return usageErr("usage: foxsync account delete")
	}
	c, err := diagClient(st)
	if err != nil {
		return err
	}
	cfg, err := st.LoadConfig()
	if err != nil {
		return err
	}
	return accountDelete(ctx, c, cfg.Server, openInBrowser, out)
}

// openInBrowser is best effort: the address is printed either way.
func openInBrowser(url string) {
	if localui.NoBrowser() {
		return
	}
	if c, err := localui.OpenCommand(url); err == nil && c.Start() == nil {
		go func() { _ = c.Wait() }()
	}
}

var privacyAdminCommands = []adminCommand{{
	name: "self-delete",
	help: "self-delete [on|off]: may people delete their own account on the website (off unless switched on)",
	run: func(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
		var set *bool
		switch {
		case len(args) == 1 && (args[0] == "on" || args[0] == "off"):
			on := args[0] == "on"
			set = &on
		case len(args) != 0:
			return usageErr("usage: foxsync admin self-delete [on|off]")
		}
		allowed, err := e.API.SelfDeletion(ctx, set)
		var refused *api.APIError
		if errors.As(err, &refused) && refused.Code == "mail_not_set_up" {
			return errors.New("this takes mail, which is not set up: a person confirms with a code sent to them. Set up mail first, on the website under Admin, Mail")
		}
		if err != nil {
			return err
		}
		word := "off: only an administrator can delete an account"
		if allowed {
			word = "on: people may delete their own account on the website"
		}
		fmt.Fprintln(out, "Deleting one's own account is "+word+".")
		return nil
	},
}}
