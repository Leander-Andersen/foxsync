// Package ini is a tiny INI reader sufficient for Mozilla's profiles.ini, installs.ini and
// compatibility.ini.
package ini

import (
	"bufio"
	"strings"
)

type Section struct {
	Name string
	Keys map[string]string
}

// Parse returns the sections in file order. Keys before any section go to a section named "".
func Parse(src []byte) []Section {
	var out []Section
	cur := -1
	sc := bufio.NewScanner(strings.NewReader(string(src)))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\xef\xbb\xbf"))
		if line == "" || line[0] == ';' || line[0] == '#' {
			continue
		}
		if line[0] == '[' {
			end := strings.IndexByte(line, ']')
			if end < 0 {
				continue
			}
			out = append(out, Section{Name: line[1:end], Keys: map[string]string{}})
			cur = len(out) - 1
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if cur < 0 {
			out = append(out, Section{Keys: map[string]string{}})
			cur = 0
		}
		out[cur].Keys[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}

// Get returns the first section with the given name.
func Get(secs []Section, name string) (Section, bool) {
	for _, s := range secs {
		if s.Name == name {
			return s, true
		}
	}
	return Section{}, false
}
