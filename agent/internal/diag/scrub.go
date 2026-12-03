// TEMPORARY developer diagnostics — remove before the repo goes public.

package diag

import (
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
)

var (
	homesMu sync.Mutex
	homes   []string
)

// AddHomes registers directories that are replaced by "~" in every recorded string.
func AddHomes(h ...string) {
	homesMu.Lock()
	defer homesMu.Unlock()
	for _, d := range h {
		d = strings.TrimRight(d, "/")
		if len(d) > 1 {
			homes = append(homes, d)
		}
	}
}

var (
	urlRE   = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://[^\s"'<>)]+`)
	emailRE = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	tokenRE = regexp.MustCompile(`\bfs(?:a|r|d|rk1)[_\-]?[A-Za-z0-9_\-]{12,}`)
	winRE   = regexp.MustCompile(`[A-Za-z]:\\[^\s"']*`)
	// an absolute unix path: a "/" at the start or after a delimiter, followed by a path character
	absRE = regexp.MustCompile(`(^|[\s"'(=\[:,])/[A-Za-z0-9._~+@%\-][^\s"'():,\]]*`)

	ageKeyRE = regexp.MustCompile(`(?i)AGE-SECRET-KEY-1[A-Z0-9]+`)
	ipv4RE   = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d{1,5})?\b`)
	ipv6RE   = regexp.MustCompile(`(?i)(?:[0-9a-f]{1,4}:){7}[0-9a-f]{1,4}|(?:[0-9a-f]{1,4}:){1,6}:(?:[0-9a-f]{1,4}(?::[0-9a-f]{1,4}){0,5})?|::(?:[0-9a-f]{1,4}:){0,6}[0-9a-f]{1,4}|::1\b`)
	// host:port, "lookup <host>" and names under the usual top-level domains; file names such as
	// prefs.js or x.default are not matched
	hostPortRE = regexp.MustCompile(`\b(?:[A-Za-z0-9-]+\.)*[A-Za-z][A-Za-z0-9-]*:\d{2,5}\b`)
	lookupRE   = regexp.MustCompile(`(lookup\s+)[^\s:]+`)
	fqdnRE     = regexp.MustCompile(`(?i)\b(?:[a-z0-9-]+\.)+(?:com|net|org|io|no|dev|app|eu|local|lan|home|internal|cloud|me|co|uk|de|se|dk|fi|nl|fr)\b`)
	extGUIDRE  = regexp.MustCompile(`(?i)\{[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\}`)
	extAtRE    = regexp.MustCompile(`[A-Za-z0-9._+\-]+@[A-Za-z0-9._\-]+`)
	blobRE     = regexp.MustCompile(`[A-Za-z0-9+/_\-]{32,}`)
	quotedRE   = regexp.MustCompile(`"[^"\n]{1,200}"`)
)

const maxStr = 300

// Scrub makes a string safe to send: URLs, emails, tokens and absolute paths are removed, the home
// directory becomes "~". It is applied to every string the package records.
func Scrub(s string) string {
	s = urlRE.ReplaceAllString(s, "<url>")
	s = emailRE.ReplaceAllString(s, "<email>")
	s = tokenRE.ReplaceAllString(s, "<token>")
	s = ageKeyRE.ReplaceAllString(s, "<token>")
	s = ipv4RE.ReplaceAllString(s, "<ip>")
	s = ipv6RE.ReplaceAllString(s, "<ip>")
	s = lookupRE.ReplaceAllString(s, "${1}<host>")
	s = hostPortRE.ReplaceAllString(s, "<host>")
	s = fqdnRE.ReplaceAllString(s, "<host>")
	s = extGUIDRE.ReplaceAllString(s, "<ext>")
	s = extAtRE.ReplaceAllString(s, "<ext>")
	homesMu.Lock()
	hs := append([]string(nil), homes...)
	homesMu.Unlock()
	if h, err := os.UserHomeDir(); err == nil && len(strings.TrimRight(h, "/")) > 1 {
		hs = append(hs, strings.TrimRight(h, "/"))
	}
	// longest first so a nested home wins over its parent
	for i := range hs {
		for j := i + 1; j < len(hs); j++ {
			if len(hs[j]) > len(hs[i]) {
				hs[i], hs[j] = hs[j], hs[i]
			}
		}
	}
	for _, h := range hs {
		s = strings.ReplaceAll(s, h, "~")
	}
	s = winRE.ReplaceAllString(s, "<path>")
	s = absRE.ReplaceAllString(s, "${1}<path>")
	s = blobRE.ReplaceAllString(s, "<blob>")
	// names chosen by the user (profiles, devices) arrive %q-quoted in error messages
	s = quotedRE.ReplaceAllStringFunc(s, func(q string) string {
		if inner := q[1 : len(q)-1]; strings.HasPrefix(inner, "<") && strings.HasSuffix(inner, ">") {
			return q
		}
		return `"<name>"`
	})
	if len(s) > maxStr {
		s = s[:maxStr]
	}
	return s
}

// RelFile normalises a profile-relative file name. Absolute paths yield "" (never sent); an origin
// directory such as "https+++example.com" in storage/ is replaced by "<origin>" because it names a site.
func RelFile(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") || (len(p) > 1 && p[1] == ':') {
		return ""
	}
	p = path.Clean(p)
	if p == "." || strings.HasPrefix(p, "..") {
		return ""
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if strings.Contains(s, "+++") || strings.Contains(s, "^") {
			segs[i] = "<origin>"
		}
		if strings.HasSuffix(s, ".xpi") {
			segs[i] = "<ext>.xpi" // names an installed add-on
		}
		if i > 0 && segs[i-1] == "browser-extension-data" {
			segs[i] = "<ext>"
		}
	}
	out := Scrub(strings.Join(segs, "/"))
	if len(out) > 200 {
		out = out[:200]
	}
	return out
}

// cleanData keeps numbers, bools and (scrubbed) strings; everything else is dropped.
func cleanData(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if len(out) >= 16 {
			break
		}
		k = Scrub(k)
		if len(k) > 40 {
			k = k[:40]
		}
		switch x := v.(type) {
		case string:
			out[k] = Scrub(x)
		case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			out[k] = x
		}
	}
	return out
}
