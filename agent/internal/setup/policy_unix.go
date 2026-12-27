//go:build !windows

package setup

import (
	"os"
	"strings"
)

// policyFile is made by an administrator, never by the package (a variable for tests).
var policyFile = "/etc/foxsync/server"

// PolicyServer is the address an administrator set for this computer ("" none) and InstallerServer what the installer of
// the computer was given (Windows only).
func PolicyServer() string {
	b, err := os.ReadFile(policyFile)
	if err != nil || len(b) > 4096 {
		return ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	return strings.TrimSpace(line)
}

// InstallerServer: there is no such value on this system.
func InstallerServer() string { return "" }
