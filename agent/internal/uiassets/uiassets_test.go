package uiassets

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"foxsync/internal/uiassets/uihash"
)

func recorded(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("%s missing: run `make ui` in agent/ (%v)", name, err)
	}
	return strings.TrimSpace(string(b))
}

// The embedded GUI must be exactly what `make ui` produced.
func TestEmbeddedDistMatchesRecordedHash(t *testing.T) {
	got, err := uihash.Tree("dist", uihash.All)
	if err != nil {
		t.Fatal(err)
	}
	if want := recorded(t, "dist.sha256"); got != want {
		t.Fatalf("agent/internal/uiassets/dist was edited by hand or is half-copied (hash %s, recorded %s); run `make ui`", got[:12], want[:12])
	}
	// the embedded FS and the directory agree
	n := 0
	_ = fs.WalkDir(FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	if n == 0 {
		t.Fatal("nothing embedded")
	}
	if _, err := fs.Stat(FS(), "index.html"); err != nil {
		t.Fatal("embedded GUI has no index.html")
	}
}

// Every file index.html loads must be embedded (a fresh clone has to build and serve without node).
func TestIndexReferencesAreEmbedded(t *testing.T) {
	b, err := fs.ReadFile(FS(), "index.html")
	if err != nil {
		t.Fatal(err)
	}
	refs := regexp.MustCompile(`(?:src|href)="\./([^"]+)"`).FindAllStringSubmatch(string(b), -1)
	if len(refs) == 0 {
		t.Fatal("index.html references nothing")
	}
	for _, m := range refs {
		if _, err := fs.Stat(FS(), m[1]); err != nil {
			t.Errorf("index.html references %s, which is not embedded", m[1])
		}
	}
}

// The embedded GUI must have been built from the current ui/ sources: fails when ui/ changed and
// `make ui` was not run. (Skipped when ui/ is absent, e.g. in a vendored copy of the agent.)
func TestEmbeddedUIIsFresh(t *testing.T) {
	ui := filepath.Join("..", "..", "..", "ui")
	if _, err := os.Stat(filepath.Join(ui, "src")); err != nil {
		t.Skip("ui/ sources not present")
	}
	got, err := uihash.Tree(ui, uihash.SourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if want := recorded(t, "ui-src.sha256"); got != want {
		t.Fatalf("ui/ changed since the embedded GUI was built (sources %s, built from %s). Run `make ui` in agent/ and commit internal/uiassets", got[:12], want[:12])
	}
}
