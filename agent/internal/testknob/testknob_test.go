package testknob

import (
	"testing"
	"time"
)

func TestMillis(t *testing.T) {
	const def = 30 * time.Second
	t.Setenv("FOXSYNC_TEST_X_MS", "250")
	t.Setenv("FOXSYNC_TEST", "")
	if got := Millis("FOXSYNC_TEST_X_MS", def); got != def {
		t.Fatalf("knob must be ignored without FOXSYNC_TEST=1, got %s", got)
	}
	t.Setenv("FOXSYNC_TEST", "1")
	if got := Millis("FOXSYNC_TEST_X_MS", def); got != 250*time.Millisecond {
		t.Fatalf("got %s", got)
	}
	for _, bad := range []string{"", "0", "-5", "abc"} {
		t.Setenv("FOXSYNC_TEST_X_MS", bad)
		if got := Millis("FOXSYNC_TEST_X_MS", def); got != def {
			t.Fatalf("value %q must fall back to the default, got %s", bad, got)
		}
	}
}
