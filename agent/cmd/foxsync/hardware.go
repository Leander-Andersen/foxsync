package main

import (
	"flag"
	"io"

	"foxsync/internal/hwid"
)

// cmdHardware shows which parts of this computer could identify it. It needs no account, opens
// no settings and sends nothing.
func cmdHardware(args []string, out io.Writer) error {
	rest, err := parse(flag.NewFlagSet("hardware", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usageErr("usage: foxsync hardware")
	}
	c, err := hwid.Scan()
	if err != nil {
		return err
	}
	hwid.Print(out, c)
	return nil
}
