package extcompat

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func mkXPI(t *testing.T, manifest string) string {
	p := filepath.Join(t.TempDir(), "x.xpi")
	f, _ := os.Create(p)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("manifest.json")
	w.Write([]byte(manifest))
	zw.Close()
	f.Close()
	return p
}

func TestRangeAndCompat(t *testing.T) {
	cases := []struct {
		manifest string
		platform string
		want     bool
	}{
		{`{"browser_specific_settings":{"gecko":{"id":"a@b","strict_min_version":"115.0"}}}`, "128.0", true},
		{`{"browser_specific_settings":{"gecko":{"strict_min_version":"140.0"}}}`, "128.0", false},
		{`{"applications":{"gecko":{"strict_min_version":"60.0","strict_max_version":"128.*"}}}`, "128.14", true},
		{`{"applications":{"gecko":{"strict_max_version":"128.*"}}}`, "129.0", false},
		{`{"applications":{"gecko":{"strict_max_version":"127.0"}}}`, "128.0", false},
		{`{"browser_specific_settings":{"gecko":{"strict_min_version":"100.0"}},"applications":{"gecko":{"strict_min_version":"200.0"}}}`, "128.0", true}, // bss wins
		{`{"name":"no gecko section"}`, "153.7.0", true},
		{`{"browser_specific_settings":{"gecko":{"strict_min_version":"115.0"}}}`, "", true}, // unknown platform
		{`{"browser_specific_settings":{"gecko":{"strict_min_version":"128.0a1"}}}`, "128.0", true},
	}
	for i, c := range cases {
		r, err := ReadRange(mkXPI(t, c.manifest))
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if got := r.Compatible(c.platform); got != c.want {
			t.Errorf("case %d (%+v vs %q): got %v want %v", i, r, c.platform, got, c.want)
		}
	}
	if _, err := ReadRange(filepath.Join(t.TempDir(), "missing.xpi")); err == nil {
		t.Error("missing xpi should fail")
	}
}

func TestPlatformVersion(t *testing.T) {
	root := t.TempDir()
	plat := filepath.Join(root, "waterfox-install")
	os.MkdirAll(plat, 0o755)
	os.WriteFile(filepath.Join(plat, "platform.ini"), []byte("[Build]\nBuildID=1\nMilestone=128.0\n"), 0o644)
	prof := filepath.Join(root, "prof")
	os.MkdirAll(prof, 0o755)
	os.WriteFile(filepath.Join(prof, "compatibility.ini"), []byte("[Compatibility]\nLastVersion=6.5.7_20260101/20260101\nLastPlatformDir="+plat+"\n"), 0o644)
	if v := PlatformVersion(prof); v != "128.0" {
		t.Fatalf("platform %q (the app version 6.5.7 must not be used)", v)
	}
	if v := AppVersion(prof); v != "6.5.7" {
		t.Fatalf("app %q", v)
	}
	// no platform.ini: application.ini [Gecko]
	os.Remove(filepath.Join(plat, "platform.ini"))
	os.WriteFile(filepath.Join(plat, "application.ini"), []byte("[App]\nVersion=6.5.7\n[Gecko]\nMinVersion=128.0\nMaxVersion=128.0\n"), 0o644)
	if v := PlatformVersion(prof); v != "128.0" {
		t.Fatalf("platform from application.ini %q", v)
	}
	// unreadable platform dir: unknown, never the Waterfox app version
	os.RemoveAll(plat)
	if v := PlatformVersion(prof); v != "" {
		t.Fatalf("want unknown, got %q", v)
	}
}

func TestNewer(t *testing.T) {
	if Newer("128.0", "153.7.0") != "153.7.0" || Newer("153.7.0", "") != "153.7.0" || Newer("", "1.0") != "1.0" {
		t.Fatal("Newer")
	}
}
