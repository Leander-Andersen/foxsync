package localui

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMissingFileIsNotAMissingConnection(t *testing.T) {
	_, err := os.Stat(filepath.Join(t.TempDir(), "gone.exe"))
	if _, e := mapErr(err); strings.Contains(e.Message, "reach the server") {
		t.Fatalf("a missing file reads: %s", e.Message)
	}
	if _, e := mapErr(&url.Error{Op: "Get", URL: "https://example.org", Err: errors.New("no route")}); !strings.Contains(e.Message, "reach the server") {
		t.Fatalf("a missing connection reads: %s", e.Message)
	}
}
