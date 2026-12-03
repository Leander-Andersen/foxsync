package snapshot

import (
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/policy"
)

func TestParseManifestRejectsBadExtensionEntries(t *testing.T) {
	mk := func(id, entry string) string {
		return `{"v":1,"files":{},"extensions":{"` + id + `":{"entry":` + entry + `}}}`
	}
	for _, bad := range []string{
		mk("a@b", `{"id":"../../../../tmp/x","location":"app-profile"}`),
		mk("a@b", `{"id":"other@b","location":"app-profile"}`),
		mk("a@b", `{"id":"a@b","location":"app-system-defaults"}`),
		mk("a@b", `{"id":"a@b","location":"app-profile","path":"/etc/evil.xpi"}`),
		mk("a@b", `{"id":"a@b","location":"app-profile","path":"${FOXSYNC_PROFILE}/../../evil.xpi"}`),
		mk("../x", `{}`),
	} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	ok := mk("a@b", `{"id":"a@b","location":"app-profile","path":"${FOXSYNC_PROFILE}/extensions/a@b.xpi"}`)
	if _, err := ParseManifest([]byte(ok)); err != nil {
		t.Fatal(err)
	}
}

func TestMaterialiseIgnoresCraftedLocalExtensionID(t *testing.T) {
	root := t.TempDir()
	prof := filepath.Join(root, "p")
	if err := os.MkdirAll(filepath.Join(prof, "extensions"), 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(root, "victim.xpi")
	if err := os.WriteFile(victim, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ej := `{"schemaVersion":37,"addons":[{"id":"../victim","location":"app-profile"}]}`
	if err := os.WriteFile(filepath.Join(prof, "extensions.json"), []byte(ej), 0o600); err != nil {
		t.Fatal(err)
	}
	in := ApplyInput{ProfileDir: prof, Pol: policy.Embedded(), Layers: map[string]*Manifest{policy.Common: {V: 1, Layer: policy.Common, Files: map[string]FileEntry{}}}}
	if _, err := Materialise(in); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("file outside the profile was removed: %v", err)
	}
}

func TestClampFileMode(t *testing.T) {
	for in, want := range map[uint32]os.FileMode{0o777: 0o644, 0o666: 0o644, 0o4755: 0o644, 0o600: 0o600, 0o700: 0o600, 0o2000: 0o600, 0o1777: 0o644} {
		if got := ClampFileMode(in); got != want {
			t.Errorf("%o -> %o want %o", in, got, want)
		}
	}
}
