package snapshot

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"runtime"
	"strings"
)

// windowsPaths: extensions.json on Windows holds the profile folder JSON-escaped with backslashes
// ("C:\\Users\\...\\extensions\\x.xpi") and, in rootURI, as a file URI ("file:///C:/Users/.../x.xpi"). A plain byte
// replace of the folder (what works on Linux) matches neither, so the absolute path leaked into snapshots. In a
// snapshot the token is always followed by forward slashes, whichever system made it, so snapshots stay portable.
var windowsPaths = runtime.GOOS == "windows"

// tokenisePaths replaces the profile folder dir inside the JSON document b with ProfileToken.
func tokenisePaths(b []byte, dir string) []byte {
	if !windowsPaths {
		b = bytes.ReplaceAll(b, []byte("file://"+uriPath(dir)), []byte("file://"+ProfileToken)) // a space is %20 there
		return bytes.ReplaceAll(b, []byte(dir), []byte(ProfileToken))
	}
	// the URI as Firefox writes it (spaces as %20) and, to be safe, unescaped
	for _, form := range []string{winURIPath(dir), "/" + strings.ReplaceAll(dir, `\`, "/")} {
		b = replaceFold(b, "file://"+form, "file://"+ProfileToken)
	}
	esc := jsonEscape(dir)
	re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(esc) + `((?:\\\\[^"\\]+)*)`)
	return re.ReplaceAllFunc(b, func(m []byte) []byte {
		rest := string(m[len(esc):])
		return []byte(ProfileToken + strings.ReplaceAll(rest, `\\`, "/"))
	})
}

// untokenisePaths is the inverse: ProfileToken back to the local folder dir, in the form each place needs.
func untokenisePaths(b []byte, dir string) []byte {
	if !windowsPaths {
		b = bytes.ReplaceAll(b, []byte("file://"+ProfileToken), []byte("file://"+uriPath(dir)))
		return bytes.ReplaceAll(b, []byte(ProfileToken), []byte(dir))
	}
	b = bytes.ReplaceAll(b, []byte("file://"+ProfileToken), []byte("file://"+winURIPath(dir)))
	esc := jsonEscape(dir)
	re := regexp.MustCompile(regexp.QuoteMeta(ProfileToken) + `((?:/[^"/\\]+)*)`)
	return re.ReplaceAllFunc(b, func(m []byte) []byte {
		rest := string(m[len(ProfileToken):])
		return []byte(esc + strings.ReplaceAll(rest, "/", `\\`))
	})
}

// winURIPath: C:\Users\Alice Smith -> /C:/Users/Alice%20Smith (the path part of the file URI Firefox writes).
func winURIPath(dir string) string {
	return uriPath("/" + strings.ReplaceAll(dir, `\`, "/"))
}

// uriPath is a path as Firefox writes it in a file URI.
func uriPath(p string) string { return (&url.URL{Path: p}).EscapedPath() }

// jsonEscape returns s as it appears inside a JSON string (without the quotes).
func jsonEscape(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	out := strings.TrimSpace(buf.String())
	return out[1 : len(out)-1]
}

// replaceFold replaces every ASCII-case-insensitive occurrence of old in b (Windows paths ignore case).
func replaceFold(b []byte, old, new string) []byte {
	re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(old))
	return re.ReplaceAll(b, []byte(strings.ReplaceAll(new, "$", "$$")))
}
