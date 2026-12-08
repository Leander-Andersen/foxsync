//go:build !windows

package desktop

import "foxsync/internal/paths"

// The login entry is a Windows concept (HKCU Run key); on other systems the freedesktop files are used.
func installLogin(paths.Env, string, bool) ([]string, error) { return nil, nil }
func removeLogin(paths.Env, bool) ([]string, error)          { return nil, nil }
func loginEntryExists(paths.Env) bool                        { return true }
