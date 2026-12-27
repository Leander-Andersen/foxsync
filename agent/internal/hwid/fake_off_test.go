//go:build !foxsynctest

package hwid

import "testing"

func TestEnvironmentCannotMakeUpHardware(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_HWID", "nic=00:11:22:33:44:55")
	if madeUp != nil {
		t.Fatal("a build without the tag can make up hardware")
	}
}
