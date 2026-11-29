// Package extcompat decides whether a WebExtension runs on a given Gecko platform version, from
// the strict_min_version / strict_max_version in its manifest.json, and finds the Gecko platform
// version of a browser profile (Waterfox's own app version is not a Gecko version).
package extcompat

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"foxsync/internal/ini"
)

// Range is the Gecko version range an extension declares. Empty = unbounded.
type Range struct {
	Min, Max string
}

type manifest struct {
	BSS struct {
		Gecko struct {
			Min string `json:"strict_min_version"`
			Max string `json:"strict_max_version"`
		} `json:"gecko"`
	} `json:"browser_specific_settings"`
	Applications struct {
		Gecko struct {
			Min string `json:"strict_min_version"`
			Max string `json:"strict_max_version"`
		} `json:"gecko"`
	} `json:"applications"`
}

const maxManifest = 4 << 20

// ReadRange reads manifest.json from an XPI (a zip) and returns its Gecko range.
// browser_specific_settings wins over the legacy applications key.
func ReadRange(xpiPath string) (Range, error) {
	zr, err := zip.OpenReader(xpiPath)
	if err != nil {
		return Range{}, err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != "manifest.json" {
			continue
		}
		if f.UncompressedSize64 > maxManifest {
			return Range{}, errors.New("manifest.json too large")
		}
		rc, err := f.Open()
		if err != nil {
			return Range{}, err
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, maxManifest))
		if err != nil {
			return Range{}, err
		}
		return RangeFromManifest(b)
	}
	return Range{}, errors.New("no manifest.json in the xpi")
}

// RangeFromManifest parses manifest.json bytes (a UTF-8 BOM is tolerated).
func RangeFromManifest(b []byte) (Range, error) {
	b = []byte(strings.TrimPrefix(string(b), "\xef\xbb\xbf"))
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return Range{}, err
	}
	g := m.BSS.Gecko
	if g.Min == "" && g.Max == "" {
		g = m.Applications.Gecko
	}
	return Range{Min: strings.TrimSpace(g.Min), Max: strings.TrimSpace(g.Max)}, nil
}

// Compatible reports whether platform satisfies the range. An unknown (empty) platform version,
// or an unparseable bound, counts as compatible: the caller cannot do better, and the browser
// itself disables an incompatible extension safely.
func (r Range) Compatible(platform string) bool {
	if platform == "" {
		return true
	}
	if r.Min != "" {
		if c, ok := compare(platform, r.Min); ok && c < 0 {
			return false
		}
	}
	if r.Max != "" {
		if c, ok := compareMax(platform, r.Max); ok && c > 0 {
			return false
		}
	}
	return true
}

func parts(v string) ([]int, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, false
	}
	var out []int
	for _, p := range strings.Split(v, ".") {
		// "128b1", "128pre1": only the leading digits count
		i := 0
		for i < len(p) && p[i] >= '0' && p[i] <= '9' {
			i++
		}
		if i == 0 {
			return nil, false
		}
		n, err := strconv.Atoi(p[:i])
		if err != nil {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// compare returns -1/0/1 for a vs b (missing components are 0).
func compare(a, b string) (int, bool) {
	pa, ok1 := parts(a)
	pb, ok2 := parts(b)
	if !ok1 || !ok2 {
		return 0, false
	}
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x < y {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

// compareMax compares platform against a strict_max_version, where a trailing ".*" (or a bare
// "*") means "any version in that series": "128.*" admits 128.0 up to 128.99.
func compareMax(platform, max string) (int, bool) {
	if max == "*" {
		return -1, true
	}
	if strings.HasSuffix(max, ".*") {
		pre := strings.TrimSuffix(max, ".*")
		pp, ok1 := parts(platform)
		px, ok2 := parts(pre)
		if !ok1 || !ok2 {
			return 0, false
		}
		for i := range px {
			var x int
			if i < len(pp) {
				x = pp[i]
			}
			if x != px[i] {
				if x < px[i] {
					return -1, true
				}
				return 1, true
			}
		}
		return 0, true // inside the series
	}
	return compare(platform, max)
}

// PlatformVersion returns the Gecko platform version of the browser that last opened a profile,
// from compatibility.ini: LastPlatformDir/platform.ini [Build] Milestone, then
// application.ini [Gecko] MaxVersion, falling back to the LastVersion of the file (the app
// version, which equals the Gecko version only for Firefox). "" when unknown.
func PlatformVersion(profileDir string) string {
	b, err := os.ReadFile(filepath.Join(profileDir, "compatibility.ini"))
	if err != nil {
		return ""
	}
	sec, ok := ini.Get(ini.Parse(b), "Compatibility")
	if !ok {
		return ""
	}
	if dir := sec.Keys["LastPlatformDir"]; filepath.IsAbs(dir) {
		if v := milestone(filepath.Join(dir, "platform.ini")); v != "" {
			return v
		}
		if v := geckoVersion(filepath.Join(dir, "application.ini")); v != "" {
			return v
		}
		if b, err := os.ReadFile(filepath.Join(dir, "application.ini")); err == nil {
			if s, ok := ini.Get(ini.Parse(b), "App"); ok && s.Keys["Version"] != "" {
				return s.Keys["Version"] // Waterfox 6.x reports its Gecko version here (e.g. 153.8.0)
			}
		}
	}
	return ""
}

// AppVersion is the LastVersion of compatibility.ini without the build ids ("153.7.0").
func AppVersion(profileDir string) string {
	b, err := os.ReadFile(filepath.Join(profileDir, "compatibility.ini"))
	if err != nil {
		return ""
	}
	sec, ok := ini.Get(ini.Parse(b), "Compatibility")
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(sec.Keys["LastVersion"], "_")
	return v
}

func milestone(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if s, ok := ini.Get(ini.Parse(b), "Build"); ok {
		return strings.TrimSpace(s.Keys["Milestone"])
	}
	return ""
}

func geckoVersion(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if s, ok := ini.Get(ini.Parse(b), "Gecko"); ok {
		if v := s.Keys["MaxVersion"]; v != "" {
			return v
		}
		return s.Keys["MinVersion"]
	}
	return ""
}

// Newer returns the larger of two version strings (unparseable loses).
func Newer(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if c, ok := compare(a, b); ok && c < 0 {
		return b
	}
	return a
}

// LastFamily says which browser last opened a profile, from compatibility.ini: the Name= of the
// application.ini in LastPlatformDir ("Waterfox" -> "waterfox", "Firefox" -> "firefox"). The app
// id cannot tell them apart (Waterfox reuses Firefox's). "" when unknown.
func LastFamily(profileDir string) string {
	b, err := os.ReadFile(filepath.Join(profileDir, "compatibility.ini"))
	if err != nil {
		return ""
	}
	sec, ok := ini.Get(ini.Parse(b), "Compatibility")
	if !ok {
		return ""
	}
	for _, key := range []string{"LastPlatformDir", "LastAppDir"} {
		dir := sec.Keys[key]
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, d := range []string{dir, filepath.Dir(dir)} {
			if ab, err := os.ReadFile(filepath.Join(d, "application.ini")); err == nil {
				if s, ok := ini.Get(ini.Parse(ab), "App"); ok {
					n := strings.ToLower(s.Keys["Name"] + " " + s.Keys["RemotingName"])
					switch {
					case strings.Contains(n, "waterfox"):
						return "waterfox"
					case strings.Contains(n, "firefox"):
						return "firefox"
					}
				}
			}
		}
		// install dir unreadable (flatpak/snap): fall back to the path itself
		l := strings.ToLower(dir)
		switch {
		case strings.Contains(l, "waterfox"):
			return "waterfox"
		case strings.Contains(l, "firefox"):
			return "firefox"
		}
	}
	return ""
}
