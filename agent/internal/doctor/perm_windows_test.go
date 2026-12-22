//go:build windows

package doctor

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"foxsync/internal/platform"
)

// denyWrite makes dir one that no new file can be made in, until the returned function is called. chmod does not do
// that on Windows; a deny entry for this user does (also for an administrator).
func denyWrite(dir string) (func(), error) {
	sid := platform.CurrentUserSID()
	if sid == "" {
		return nil, fmt.Errorf("the user's SID is not known")
	}
	if out, err := exec.Command("icacls", dir, "/deny", "*"+sid+":(WD,AD)").CombinedOutput(); err != nil {
		return nil, fmt.Errorf("icacls /deny: %v: %s", err, out)
	}
	return func() { _ = exec.Command("icacls", dir, "/remove:d", "*"+sid).Run() }, nil
}

// checkPrivate fails the test when the file's access list names Everyone, Users or Authenticated Users. Modes mean
// nothing on Windows: the file is protected by the list it inherits from its folder.
func checkPrivate(t *testing.T, file string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(file, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	sddl := sd.String()
	for _, group := range []string{";;;WD)", ";;;BU)", ";;;AU)"} {
		if strings.Contains(sddl, group) {
			t.Fatalf("other users can reach %s: %s", file, sddl)
		}
	}
}
