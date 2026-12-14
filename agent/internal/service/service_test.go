package service

import (
	"os"
	"strings"
	"testing"

	"foxsync/internal/paths"
)

func TestAutostartIdempotentAndUninstall(t *testing.T) {
	linuxSchedulersOnly(t)
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	env, _ := paths.Resolve()
	for i := 0; i < 2; i++ {
		r, err := Install(env, "/home/u/.local/bin/foxsync", Options{Method: Autostart})
		if err != nil || r.Method != Autostart {
			t.Fatal(r, err)
		}
	}
	b, err := os.ReadFile(desktopPath(env))
	if err != nil || !strings.Contains(string(b), `Exec="/home/u/.local/bin/foxsync" daemon`) {
		t.Fatalf("%s %v", b, err)
	}
	if _, err := Install(env, "/home/u/.local/bin/foxsync", Options{Method: Systemd}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(UnitText("/a b/foxsync"), `ExecStart="/a b/foxsync" daemon`) {
		t.Fatal("unit exec line")
	}
	done, err := Uninstall(env, Options{})
	if err != nil || len(done) != 2 {
		t.Fatalf("%v %v", done, err)
	}
	if _, err := os.Stat(desktopPath(env)); err == nil {
		t.Fatal("desktop file still there")
	}
}

func TestCronBlockStrip(t *testing.T) {
	cur := "MAILTO=x\n0 1 * * * echo hi\n" + CronBlock("/x/foxsync") + "5 5 * * * other\n"
	got := stripBlock(cur)
	if strings.Contains(got, "foxsync") || !strings.Contains(got, "echo hi") || !strings.Contains(got, "other") {
		t.Fatalf("%q", got)
	}
	// re-adding yields exactly one block
	again := stripBlock(got) + "\n" + CronBlock("/x/foxsync")
	if strings.Count(again, cronBegin) != 1 {
		t.Fatal("duplicate blocks")
	}
	if _, err := Install(paths.Env{}, "relative/foxsync", Options{Method: Autostart}); err == nil {
		t.Fatal("relative exe accepted")
	}
}
