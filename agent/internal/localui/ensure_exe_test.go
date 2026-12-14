package localui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/state"
)

// EnsureServer accepts the absolute program path of the system it runs on (C:\... on Windows) and refuses a
// relative one.
func TestEnsureServerAcceptsThisSystemsAbsolutePath(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	missing := filepath.Join(t.TempDir(), "no-such-foxsync.exe")
	if !filepath.IsAbs(missing) {
		t.Fatalf("test setup: %s is not absolute", missing)
	}
	_, err = EnsureServer(ctx, st, missing)
	if err == nil || strings.Contains(err.Error(), "absolute path") {
		t.Fatalf("an absolute path must be tried (and fail to start), got %v", err)
	}
	if _, err := EnsureServer(ctx, st, "foxsync"); err == nil || !strings.Contains(err.Error(), "absolute path") {
		t.Fatalf("a relative path must be refused, got %v", err)
	}
}
