package platform

import (
	"os"
	"path/filepath"
)

// MSIMarker is the file the MSI for one person puts beside the programs (DESIGN section 120).
const MSIMarker = "foxsync.installed"

// FromMSI says whether Windows Installer installed the program at exe for this person.
func FromMSI(exe string) bool {
	_, err := os.Stat(filepath.Join(filepath.Dir(exe), MSIMarker))
	return exe != "" && err == nil
}
