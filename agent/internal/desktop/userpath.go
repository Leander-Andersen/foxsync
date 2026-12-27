package desktop

import (
	"errors"
	"os"
	"strings"
)

// withoutDir is a Windows PATH value without the entries that name dir. Everything else stays byte for byte.
func withoutDir(list, dir string, expand func(string) string) string {
	want := strings.TrimRight(dir, `\`)
	var keep []string
	found := false
	for _, p := range strings.Split(list, ";") {
		if p != "" && strings.EqualFold(strings.TrimRight(expand(p), `\`), want) {
			found = true
			continue
		}
		keep = append(keep, p)
	}
	if !found {
		return list
	}
	return strings.Join(keep, ";")
}

// withDir is a Windows PATH value with dir at its end, or list unchanged when it names dir already.
func withDir(list, dir string, expand func(string) string) string {
	want := strings.TrimRight(dir, `\`)
	for _, p := range strings.Split(list, ";") {
		if p != "" && strings.EqualFold(strings.TrimRight(expand(p), `\`), want) {
			return list
		}
	}
	if list = strings.TrimRight(list, ";"); list == "" {
		return dir
	}
	return list + ";" + dir
}

// LinkCommandFor is what Windows runs for a foxsync:// link: the program with exactly the link as one argument.
func LinkCommandFor(gui string) string { return `"` + gui + `" link "%1"` }

// commandIn reports whether the quoted program of a registered command lies in dir.
func commandIn(command, dir string) bool {
	program, _, ok := strings.Cut(strings.TrimPrefix(command, `"`), `"`)
	if !ok || !strings.HasPrefix(command, `"`) {
		return false
	}
	i := strings.LastIndexByte(program, '\\')
	return i > 0 && strings.EqualFold(program[:i], strings.TrimRight(dir, `\`))
}

// programGone says that a command line names a quoted program that is not there.
func programGone(command string) bool {
	rest, quoted := strings.CutPrefix(command, `"`)
	program, _, ok := strings.Cut(rest, `"`)
	if !quoted || !ok {
		return false // not one of ours to judge
	}
	_, err := os.Stat(program)
	return errors.Is(err, os.ErrNotExist)
}
