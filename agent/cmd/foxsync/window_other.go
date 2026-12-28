//go:build !windows

package main

import (
	"context"
	"errors"

	"foxsync/internal/setup"
	"foxsync/internal/state"
)

var errNoWindow = errors.New("there is no setup window on this system; run: foxsync setup --server https://…")

func showWindow(context.Context, *state.State, string) error { return errNoWindow }

func showSetup(setup.Window, setup.Actions) error { return errNoWindow }
