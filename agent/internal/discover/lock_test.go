package discover

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestConcurrentRegisterProfileKeepsEveryEntry(t *testing.T) {
	SetLockDir(t.TempDir())
	defer SetLockDir("")
	root := t.TempDir()
	const n = 16
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := RegisterProfile(root, fmt.Sprintf("p%d", i), fmt.Sprintf("dir%d", i)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	b, err := os.ReadFile(filepath.Join(root, "profiles.ini"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(b), "[Profile"); got != n {
		t.Fatalf("%d of %d entries in profiles.ini:\n%s", got, n, b)
	}
}
