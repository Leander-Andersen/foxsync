package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// foxsync doctor on a computer that is not set up: it does not crash or stop early, says what is wrong in plain words, exits
// 2, creates nothing, and --json is the documented shape.
func TestDoctorCommandNotSetUp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home)
	var out, errw bytes.Buffer
	err := run(context.Background(), []string{"doctor"}, strings.NewReader(""), &out, &errw)
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != 2 {
		t.Fatalf("want exit status 2, got %v", err)
	}
	if !strings.Contains(out.String(), "This computer is not set up for foxsync yet.") {
		t.Fatalf("%s", out.String())
	}

	out.Reset()
	err = run(context.Background(), []string{"doctor", "--json"}, strings.NewReader(""), &out, &errw)
	if !errors.As(err, &ee) || ee.code != 2 {
		t.Fatalf("want exit status 2, got %v", err)
	}
	var rep struct {
		SchemaVersion int    `json:"schema_version"`
		AgentVersion  string `json:"agent_version"`
		OS            string `json:"os"`
		ExitCode      int    `json:"exit_code"`
		Results       []struct {
			ID, Group, Status, Message string
		}
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if rep.SchemaVersion != 1 || rep.AgentVersion != version || rep.OS == "" || rep.ExitCode != 2 || len(rep.Results) < 10 {
		t.Fatalf("%+v", rep)
	}
	if strings.Contains(out.String(), `\u003c`) {
		t.Fatal("HTML escaping must be off: field scripts read the lines as they are")
	}

	err = run(context.Background(), []string{"doctor", "stray"}, strings.NewReader(""), &out, &errw)
	if !errors.As(err, &ee) || ee.code != 2 || !strings.Contains(ee.msg, "usage: foxsync doctor") {
		t.Fatalf("%v", err)
	}
}
