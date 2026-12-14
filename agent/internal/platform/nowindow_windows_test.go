package platform

import (
	"os/exec"
	"syscall"
	"testing"
)

// NoWindow adds CREATE_NO_WINDOW and keeps flags set before (Detach's, for example).
func TestNoWindowKeepsOtherFlags(t *testing.T) {
	c := exec.Command("cmd.exe")
	NoWindow(c)
	if c.SysProcAttr == nil || c.SysProcAttr.CreationFlags&createNoWindow == 0 || !c.SysProcAttr.HideWindow {
		t.Fatalf("no CREATE_NO_WINDOW: %+v", c.SysProcAttr)
	}
	d := exec.Command("cmd.exe")
	d.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
	NoWindow(d)
	if d.SysProcAttr.CreationFlags != createNewProcessGroup|createNoWindow {
		t.Fatalf("flags %#x", d.SysProcAttr.CreationFlags)
	}
}
