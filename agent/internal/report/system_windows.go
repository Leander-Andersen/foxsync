package report

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// system names the Windows version and build.
func system() string {
	v := windows.RtlGetVersion()
	return fmt.Sprintf("Windows %d.%d build %d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
}
