//go:build !windows

package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/paths"
)

// fakeCrontab puts a made-up crontab(1) first on the PATH; list is what it does for -l. The real one is never called.
func fakeCrontab(t *testing.T, list string) (tab string, env paths.Env) {
	t.Helper()
	dir := t.TempDir()
	tab = filepath.Join(dir, "tab")
	script := "#!/bin/sh\nif [ \"$1\" = -l ]; then " + list + "; fi\ncat > '" + tab + "'\n"
	script = strings.ReplaceAll(script, "TAB", "'"+tab+"'")
	if err := os.WriteFile(filepath.Join(dir, "crontab"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("FOXSYNC_HOME", dir)
	return tab, paths.Env{Home: dir, ConfigDir: dir, DataDir: dir, XDGConfig: dir}
}

const otherJob = "0 3 * * * /home/alice/bin/backup.sh\n"

func TestCrontabReadErrorKeepsTheUsersJobs(t *testing.T) {
	tab, env := fakeCrontab(t, "echo 'crontab: cannot read: Input/output error' >&2; exit 1")
	if err := os.WriteFile(tab, []byte(otherJob), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Install(env, "/opt/foxsync", Options{Method: Cron})
	if err == nil || !strings.Contains(err.Error(), "Input/output error") {
		t.Fatalf("want the message of crontab, got %v", err)
	}
	if b, _ := os.ReadFile(tab); string(b) != otherJob {
		t.Fatalf("the crontab was written: %q", b)
	}
}

func TestCrontabWarningsAreNoJobs(t *testing.T) {
	tab, env := fakeCrontab(t, "echo 'warning: something' >&2; cat TAB; exit 0")
	if err := os.WriteFile(tab, []byte(otherJob), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(env, "/opt/foxsync", Options{Method: Cron}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(tab)
	if !strings.HasPrefix(string(b), otherJob+cronBegin) || strings.Contains(string(b), "warning") {
		t.Fatalf("crontab: %q", b)
	}
}

func TestNoCrontabYetIsEmpty(t *testing.T) {
	for _, say := range []string{"no crontab for alice", "crontab: can'\\''t open '\\''alice'\\'': No such file or directory"} {
		tab, env := fakeCrontab(t, "echo '"+say+"' >&2; exit 1")
		if _, err := Install(env, "/opt/foxsync", Options{Method: Cron}); err != nil {
			t.Fatal(say, err)
		}
		if b, _ := os.ReadFile(tab); string(b) != CronBlock("/opt/foxsync") {
			t.Fatalf("crontab: %q", b)
		}
	}
}
