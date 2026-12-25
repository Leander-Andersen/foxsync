package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"foxsync/internal/engine"
)

func runAdmin(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	var out bytes.Buffer
	err := run(context.Background(), args, strings.NewReader(""), &out, io.Discard)
	return out.String(), err
}

func withAdminCommands(t *testing.T, c []adminCommand) {
	t.Helper()
	old := adminCommands
	adminCommands = c
	t.Cleanup(func() { adminCommands = old })
}

func TestAdminWithoutCommandsIsNotAdvertised(t *testing.T) {
	withAdminCommands(t, nil)
	if help, err := runAdmin(t, "help"); err != nil || strings.Contains(help, "admin <command>") {
		t.Fatalf("general help: %v\n%s", err, help)
	}
	for _, args := range [][]string{{"admin"}, {"admin", "help"}, {"admin", "--help"}} {
		out, err := runAdmin(t, args...)
		if err != nil || !strings.Contains(out, "no admin commands yet") || !strings.Contains(out, "website") {
			t.Fatalf("%v: %v %q", args, err, out)
		}
	}
	_, err := runAdmin(t, "admin", "devices")
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != 2 {
		t.Fatalf("unknown command: %v", err)
	}
}

func TestAdminWithACommandIsListedAndAdvertised(t *testing.T) {
	withAdminCommands(t, []adminCommand{{name: "things", help: "list the things", run: func(context.Context, *engine.Engine, []string, io.Writer) error { return nil }}})
	help, err := runAdmin(t, "help")
	if err != nil || !strings.Contains(help, "  admin <command> [flags]") || !strings.Contains(help, "\n  version ") {
		t.Fatalf("general help: %v\n%s", err, help)
	}
	out, err := runAdmin(t, "admin")
	if err != nil || !strings.Contains(out, "things") || !strings.Contains(out, "list the things") {
		t.Fatalf("admin help: %v %q", err, out)
	}
	// a command needs a connected computer: this one is not
	if _, err := runAdmin(t, "admin", "things"); err == nil {
		t.Fatal("ran without a connected computer")
	}
}
