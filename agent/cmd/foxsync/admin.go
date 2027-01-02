package main

// `foxsync admin ...`: what an administrator does from their own computer. The website can do all of it; each group of
// commands lives in its own admin_<group>.go. While there is no command, the general help does not mention it.

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"foxsync/internal/engine"
	"foxsync/internal/state"
)

// adminCommand is one `foxsync admin <name>`. It needs a computer whose account holds an administrator's address: the
// server refuses the others (explain that with explainAdminErr). Every command has --json.
type adminCommand struct {
	name string // what is typed after "admin"
	help string // one line for the list of commands
	run  func(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error
}

var adminCommands = slices.Concat(accountAdminCommands, auditAdminCommands, backupAdminCommands, deviceAdminCommands, inviteAdminCommands, installerAdminCommands, diagAdminCommands, privacyAdminCommands, costAdminCommands, reportAdminCommands)

// generalUsage is the help of foxsync itself.
func generalUsage() string {
	if len(adminCommands) == 0 {
		return usage
	}
	const line = "  admin <command> [flags]             administrators: the server from this computer (foxsync admin: the commands)\n"
	return strings.Replace(usage, "  version  ", line+"  version  ", 1)
}

func adminUsage(st *state.State) string {
	var b strings.Builder
	if len(adminCommands) == 0 {
		b.WriteString("This version of foxsync has no admin commands yet. Administration is on the website, under Admin")
		if cfg, err := st.LoadConfig(); err == nil && cfg.Server != "" {
			fmt.Fprintf(&b, ": %s/app/#/admin/accounts", strings.TrimRight(cfg.Server, "/"))
		}
		b.WriteString("\n")
		return b.String()
	}
	b.WriteString("usage: foxsync admin <command> [flags]\n\nFor computers of an administrator's account.\n\n")
	for _, c := range adminCommands {
		fmt.Fprintf(&b, "  %-18s %s\n", c.name, c.help)
	}
	return b.String()
}

func cmdAdmin(ctx context.Context, st *state.State, args []string, out, errw io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(out, adminUsage(st))
		return nil
	}
	i := slices.IndexFunc(adminCommands, func(c adminCommand) bool { return c.name == args[0] })
	if i < 0 {
		return usageErr("there is no admin command %q (foxsync admin lists them)", args[0])
	}
	e, err := engine.Open(ctx, st, out, errw)
	if err != nil {
		return err
	}
	return adminCommands[i].run(ctx, e, args[1:], out)
}
