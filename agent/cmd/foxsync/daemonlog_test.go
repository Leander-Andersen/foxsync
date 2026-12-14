package main

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("the handle is invalid") }

// A daemon without a usable stderr (started by Task Scheduler on Windows) still writes its log file.
func TestDaemonLogWithoutStderr(t *testing.T) {
	var file bytes.Buffer
	w := daemonLogWriter(failingWriter{}, &file)
	if _, err := fmt.Fprintln(w, `level=info msg="daemon started"`); err != nil {
		t.Fatalf("a broken stderr must not fail the log: %v", err)
	}
	if file.String() != "level=info msg=\"daemon started\"\n" {
		t.Fatalf("log file got %q", file.String())
	}
	var errw bytes.Buffer
	file.Reset()
	fmt.Fprint(daemonLogWriter(&errw, &file), "x")
	if errw.String() != "x" || file.String() != "x" {
		t.Fatalf("both get the line when stderr works: %q %q", errw.String(), file.String())
	}
}
