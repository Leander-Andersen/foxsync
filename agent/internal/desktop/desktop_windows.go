//go:build windows

package desktop

import (
	"os"

	"foxsync/internal/paths"
)

// runKeyAllowed: under FOXSYNC_HOME (tests, simulated computers) the real registry is never touched.
func runKeyAllowed() bool { return os.Getenv("FOXSYNC_HOME") == "" }

// installLogin does nothing: the start at sign-in is the person's answer (service.SetSignIn).
func installLogin(paths.Env, string, bool) ([]string, error) { return nil, nil }

// removeLogin does nothing either: uninstall-service takes the entries away (service.Uninstall).
func removeLogin(paths.Env, bool) ([]string, error) { return nil, nil }
