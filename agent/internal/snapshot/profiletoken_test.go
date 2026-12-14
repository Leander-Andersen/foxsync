package snapshot

import (
	"encoding/json"
	"strings"
	"testing"
)

const winProf = `C:\Users\Alice Smith\AppData\Roaming\Mozilla\Firefox\Profiles\abc.Work`

// What Firefox writes on Windows: the path JSON-escaped with backslashes, rootURI as a file URI with %20.
const winExtJSON = `{"addons":[{"id":"a@example.org","location":"app-profile","path":"C:\\Users\\Alice Smith\\AppData\\Roaming\\Mozilla\\Firefox\\Profiles\\abc.Work\\extensions\\a@example.org.xpi","rootURI":"jar:file:///C:/Users/Alice%20Smith/AppData/Roaming/Mozilla/Firefox/Profiles/abc.Work/extensions/a@example.org.xpi!/"}]}`

const tokJSON = `{"addons":[{"id":"a@example.org","location":"app-profile","path":"${FOXSYNC_PROFILE}/extensions/a@example.org.xpi","rootURI":"jar:file://${FOXSYNC_PROFILE}/extensions/a@example.org.xpi!/"}]}`

func withWinPaths(t *testing.T, on bool) {
	old := windowsPaths
	windowsPaths = on
	t.Cleanup(func() { windowsPaths = old })
}

// The absolute Windows path used to stay in the snapshot (a raw byte replace never matched the escaped form), and the
// snapshot was then refused everywhere ("path is outside the profile").
func TestTokeniseWindowsExtensionsJSON(t *testing.T) {
	withWinPaths(t, true)
	got := string(tokenisePaths([]byte(winExtJSON), winProf))
	if got != tokJSON {
		t.Fatalf("tokenised:\n%s\nwant\n%s", got, tokJSON)
	}
	// drive letter and folder case may differ from the discovered path
	if got := string(tokenisePaths([]byte(strings.ReplaceAll(winExtJSON, `C:\\Users`, `c:\\users`)), winProf)); strings.Contains(got, `Users`) || strings.Contains(got, `users\\`) {
		t.Fatalf("case variant not tokenised: %s", got)
	}
}

func TestUntokeniseOnWindowsGivesValidNativeJSON(t *testing.T) {
	withWinPaths(t, true)
	got := untokenisePaths([]byte(tokJSON), winProf)
	if string(got) != winExtJSON {
		t.Fatalf("untokenised:\n%s\nwant\n%s", got, winExtJSON)
	}
	var v any
	if err := json.Unmarshal(got, &v); err != nil {
		t.Fatalf("not valid JSON: %v", err)
	}
}

// A snapshot made on Linux (same tokenised form) applied on Windows, and the reverse.
func TestTokenisedFormIsTheSameOnLinux(t *testing.T) {
	withWinPaths(t, false)
	lin := `/home/alice/.mozilla/firefox/abc.Work`
	linJSON := strings.NewReplacer("${FOXSYNC_PROFILE}", lin).Replace(tokJSON)
	if got := string(tokenisePaths([]byte(linJSON), lin)); got != tokJSON {
		t.Fatalf("linux tokenise changed: %s", got)
	}
	if got := string(untokenisePaths([]byte(tokJSON), lin)); got != linJSON {
		t.Fatalf("linux untokenise changed: %s", got)
	}
}
