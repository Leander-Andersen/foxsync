//go:build !windows

package report

import (
	"os"
	"strings"
)

// system names the system, as it names itself.
func system() string {
	var name, kernel string
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
				name = strings.Trim(v, `"`)
			}
		}
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		kernel = strings.TrimSpace(string(b))
	}
	return strings.TrimSpace(name + " " + kernel)
}
