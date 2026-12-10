//go:build !windows

package platform

// CurrentUserSID is the Windows security identifier of the current user; empty on other systems.
func CurrentUserSID() string { return "" }
