package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWaitSessionSave(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()

	// no Firefox session file (Chromium, or a browser that never saved): no wait at all
	t0 := time.Now()
	waitSessionSave(ctx, dir, 5*time.Second)
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("waited %s without a session file", d)
	}

	f := filepath.Join(dir, "sessionstore-backups", "recovery.jsonlz4")
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	t0 = time.Now()
	waitSessionSave(ctx, dir, 600*time.Millisecond)
	if d := time.Since(t0); d < 550*time.Millisecond || d > 3*time.Second {
		t.Fatalf("returned after %s; want the whole wait", d)
	}

	// a cancelled restart does not keep waiting
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	t0 = time.Now()
	err := waitSessionSave(cctx, dir, 5*time.Second)
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("waited %s after cancel", d)
	}
	// ...and says so, so the caller does not go on and close the browser it will not open again
	if err == nil {
		t.Fatal("a cancelled wait must return the cancellation")
	}
}
