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
