//go:build !windows

package desktop

import "foxsync/internal/paths"

// The login entry is a Windows concept (HKCU Run key); on other systems the freedesktop files are used.
func installLogin(paths.Env, string, bool) ([]string, error) { return nil, nil }
func removeLogin(paths.Env, bool) ([]string, error)          { return nil, nil }
func loginEntryExists(paths.Env) bool                        { return true }
func ensureApps(string) error                                { return nil }

// RemoveInstall removes what the Windows installer registered; elsewhere the installer registers nothing.
func RemoveInstall(paths.Env, string, bool) ([]string, error) { return nil, nil }

// AddInstall: on this system install-desktop writes everything there is.
func AddInstall(paths.Env, string) error { return nil }

// registerLink: the link is written with the desktop entries (desktop.go).
func registerLink(string, bool) error { return nil }

// removeLink: see registerLink.
func removeLink(string, bool) (bool, error) { return false, nil }
