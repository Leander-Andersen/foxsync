//go:build !windows

package service

import (
	"os/exec"
	"testing"
)

// A systemctl that systemd ended together with the unit means the restart was accepted; one that failed by itself does not.
func TestStoppedWithUs(t *testing.T) {
	if err := exec.Command("sh", "-c", "kill -TERM $$").Run(); err == nil || !stoppedWithUs(err) {
		t.Errorf("ended by a signal: %v is read as a failure", err)
	}
	if err := exec.Command("sh", "-c", "exit 1").Run(); err == nil || stoppedWithUs(err) {
		t.Errorf("failed by itself: %v is read as accepted", err)
	}
	if stoppedWithUs(exec.ErrNotFound) {
		t.Error("no systemctl at all is read as accepted")
	}
}
