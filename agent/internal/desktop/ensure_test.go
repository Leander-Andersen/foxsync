package desktop

import (
	"os"
	"testing"
)

func TestEnsureWritesMissingEntryOnceAndRespectsOptOut(t *testing.T) {
	linuxOnly(t)
	env := testEnv(t)
	if done, err := Ensure(env, "/bin/foxsync", true); err != nil || len(done) != 0 {
		t.Fatalf("opted out: %v %v", done, err)
	}
	if _, err := os.Stat(appEntryPath(env)); err == nil {
		t.Fatal("wrote an entry although the owner removed it on purpose")
	}
	done, err := Ensure(env, "/bin/foxsync", false)
	if err != nil || len(done) == 0 {
		t.Fatalf("missing entry not written: %v %v", done, err)
	}
	if err := os.WriteFile(appEntryPath(env), []byte("[Desktop Entry]\nName=mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if done, err := Ensure(env, "/bin/foxsync", false); err != nil || len(done) != 0 {
		t.Fatalf("an existing entry must be left alone: %v %v", done, err)
	}
	if b, _ := os.ReadFile(appEntryPath(env)); string(b) != "[Desktop Entry]\nName=mine\n" {
		t.Fatal("entry was rewritten")
	}
}
