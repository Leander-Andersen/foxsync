package desktop

import (
	"strings"
	"testing"
)

func TestWithoutDir(t *testing.T) {
	expand := func(s string) string { return strings.ReplaceAll(s, "%LOCALAPPDATA%", `C:\Users\a\AppData\Local`) }
	const dir = `C:\Users\a\AppData\Local\foxsync`
	for in, want := range map[string]string{
		`C:\x;` + dir:                        `C:\x`,
		dir + `\;%USERPROFILE%\bin`:          `%USERPROFILE%\bin`,
		`C:\x;%localappdata%\y;C:\z`:         `C:\x;%localappdata%\y;C:\z`,
		`C:\x;%LOCALAPPDATA%\FoxSync;C:\z;`:  `C:\x;C:\z;`,
		`C:\x;;` + dir + `2;` + dir + `\sub`: `C:\x;;` + dir + `2;` + dir + `\sub`,
		dir:                                  ``,
	} {
		if got := withoutDir(in, dir, expand); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
