package platform

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The program may be started from the Downloads folder (foxsync-setup-….exe), where anything can lie beside it: every
// DLL is loaded from the system folder only (windows.NewLazySystemDLL).
func TestNoDLLIsLoadedByName(t *testing.T) {
	bad := regexp.MustCompile(`\b(NewLazyDLL|LoadLibrary|LoadLibraryEx|LoadDLL|MustLoadDLL)\(`)
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		b, err := os.ReadFile(path)
		if err == nil && bad.Match(b) {
			t.Errorf("%s loads a DLL by name", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
