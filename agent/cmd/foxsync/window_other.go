//go:build !windows

package main

import (
	"context"
	"errors"

	"foxsync/internal/state"
)

func showWindow(context.Context, *state.State, string) error {
	return errors.New("there is no setup window on this system; run: foxsync setup --server https://…")
}
