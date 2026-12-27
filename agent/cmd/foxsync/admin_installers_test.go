package main

import (
	"strings"
	"testing"

	"foxsync/internal/api"
)

func TestPrintInstallers(t *testing.T) {
	var b strings.Builder
	sum := strings.Repeat("a", 64)
	err := printInstallers(&b, "https://sync.example.org", &api.Installers{Version: "0.13.0", Files: map[string]api.InstallerFile{
		"windows.msi":     {Name: "foxsync-0.13.0.msi", SHA256: sum},
		"linux-amd64.deb": {Name: "foxsync_0.13.0_amd64.deb", SHA256: sum},
		// a name that must not end up in a command somebody pastes
		"linux-arm64.deb": {Name: "x.deb; rm -rf ~", SHA256: sum},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"msiexec /i foxsync-0.13.0.msi /qn SERVER=https://sync.example.org", "apt install ./foxsync_0.13.0_amd64.deb", "leaves each person's own copy", "not yet tested by us", "Use the MSI", "wrong user", "Intune and other management tools", "MB)"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in:\n%s", want, b.String())
		}
	}
	if strings.Contains(b.String(), "rm -rf") {
		t.Error("a bad name was printed")
	}
	b.Reset()
	_ = printInstallers(&b, "https://sync.example.org", nil)
	if !strings.Contains(b.String(), "no installers yet") {
		t.Error(b.String())
	}
}
