//go:build !windows

package doctor

import (
	"os"
	"testing"
)

// denyWrite makes dir one that no new file can be made in, until the returned function is called.
func denyWrite(dir string) (func(), error) {
	if err := os.Chmod(dir, 0o500); err != nil {
		return nil, err
	}
	return func() { _ = os.Chmod(dir, 0o700) }, nil
}

// checkPrivate fails the test when another user of the computer can read the file.
func checkPrivate(t *testing.T, file string) {
	t.Helper()
	st, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}
