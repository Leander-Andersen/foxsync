package desktop

import "strings"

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
