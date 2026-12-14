//go:build windows

package fsutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A junction inside a profile (mklink /J) must not be written through: a pull would otherwise land outside the profile.
func TestResolveUnderRefusesJunction(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "chrome")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, out)
	}
	if _, err := ResolveUnder(root, "chrome/userChrome.css"); err == nil {
		t.Fatal("a path through a junction was accepted")
	}
	if _, err := ResolveUnder(root, "chrome"); err == nil {
		t.Fatal("the junction itself was accepted as a target")
	}
	if _, err := os.Stat(filepath.Join(outside, "userChrome.css")); err == nil {
		t.Fatal("a file appeared outside the profile")
	}
}
