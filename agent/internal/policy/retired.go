package policy

import (
	_ "embed"
	"regexp"
	"slices"
)

//go:embed firefox_retired.txt
var firefoxRetiredText string

var firefoxRetired = func() (out []*regexp.Regexp) {
	for glob := range nameSet(firefoxRetiredText) {
		re, err := compileGlob("pref", glob)
		if err != nil {
			panic(err)
		}
		out = append(out, re)
	}
	return out
}()

// RetiredPref says whether a Firefox-family setting stopped travelling after agents had already sent it.
func RetiredPref(name string) bool {
	return slices.ContainsFunc(firefoxRetired, func(re *regexp.Regexp) bool { return re.MatchString(name) })
}
