//go:build windows

package release

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// There are no shell scripts on Windows, so the test binary doubles as the fake program: a copy of it with the
// version appended as a trailer. When it is started with the argument "version" (and nothing else) it prints
// that version in the format foxsync uses, or fails when it has no trailer; any other start runs the tests.
const verMark = "\nFOXSYNC-FAKE-VERSION="

var (
	selfOnce  sync.Once
	selfBytes []byte
)

func self(t testing.TB) []byte {
	selfOnce.Do(func() {
		exe, err := os.Executable()
		if err == nil {
			selfBytes, err = os.ReadFile(exe)
		}
		if err != nil {
			t.Fatal(err)
		}
	})
	return selfBytes
}

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		b, err := os.ReadFile(exe)
		if err != nil {
			os.Exit(2)
		}
		i := bytes.LastIndex(b, []byte(verMark))
		if i < 0 {
			os.Exit(1)
		}
		fmt.Printf("foxsync %s (commit x)\n", bytes.TrimSpace(b[i+len(verMark):]))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func script(t testing.TB, v string) []byte {
	return append(append(append([]byte{}, self(t)...), verMark...), v+"\n"...)
}

func noVersionProg(t testing.TB) []byte { return append([]byte{}, self(t)...) }

// writeProg writes a fake program that answers `version` with v ("" = it cannot tell). A program written just now
// is scanned by the antivirus the first time it starts, which can take longer than the five seconds the version
// check allows; starting it once here, with time to spare, takes that delay out of the test.
func writeProg(t testing.TB, path, v string) error {
	b := noVersionProg(t)
	if v != "" {
		b = script(t, v)
	}
	// the file may still be mapped for a moment by the scan or by the program that just ran from it
	var err error
	for i := 0; i < 40; i++ {
		if err = os.WriteFile(path, b, 0o755); err == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, path, "version").Run()
	return nil
}
