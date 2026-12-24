package snapshot

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/policy"
)

// A file is staged while something writes it: first emptied, a moment later full, as a plain write does. What is staged
// is one of its versions and never the empty or half one, which would go out as a change nobody made.
func TestStageWhileAFileIsWritten(t *testing.T) {
	prof, root := t.TempDir(), t.TempDir()
	css, prefs := filepath.Join(prof, "chrome", "a.css"), filepath.Join(prof, "prefs.js")
	_ = os.MkdirAll(filepath.Dir(css), 0o700)
	whole := func(n byte) []byte { return bytes.Repeat([]byte{'a' + n}, 5000) }
	pref := []byte("user_pref(\"browser.startup.homepage\", \"https://example.org\");\n")
	write := func(p string, b []byte, wait time.Duration) {
		f, err := os.Create(p)
		if err != nil {
			t.Error(err)
			return
		}
		time.Sleep(wait)
		_, _ = f.Write(b[:len(b)/2])
		time.Sleep(wait)
		_, _ = f.Write(b[len(b)/2:])
		_ = f.Close()
	}
	write(css, whole(0), 0)
	write(prefs, pref, 0)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for i := byte(1); ; i++ {
			write(css, whole(i%20), 2*time.Millisecond)
			write(prefs, pref, 2*time.Millisecond)
			select {
			case <-stop:
				return
			case <-time.After(60 * time.Millisecond):
			}
		}
	}()
	for i := range 60 {
		s, err := Stage(prof, root, policy.Embedded())
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(s.Files["chrome/a.css"].StagePath)
		if err != nil || len(b) != 5000 || !bytes.Equal(b, whole(b[0]-'a')) {
			t.Errorf("round %d: staged %d bytes, not one version (%v)", i, len(b), err)
		}
		if s.Prefs[policy.Common]["browser.startup.homepage"] == nil && s.Prefs[policy.Native]["browser.startup.homepage"] == nil {
			t.Errorf("round %d: the setting is gone", i)
		}
		s.Cleanup()
	}
	close(stop)
	<-done
}
