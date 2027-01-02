// Package report builds what "Report a problem" sends (DESIGN section 122): the person's words and what the program can
// say about itself around the time they name. Only listed fields go in; every free text on the way passes Clean.
package report

import (
	"regexp"
	"sort"
	"strings"
)

// Cleaner takes out of a text what never leaves the computer.
type Cleaner struct {
	Homes []string // the home folders: become ~
	User  string   // the user name: becomes ~, as does the home folder's name
	// Names are replaced as they stand (the computer's and the profiles' names, when they are to be left out).
	Names map[string]string
}

var (
	rePEM    = regexp.MustCompile(`-----BEGIN[\s\S]*?(-----END [A-Z0-9 ]+-----|$)`)
	reKeys   = regexp.MustCompile(`(?i)\b(fsrk1[a-z0-9-]+|AGE-SECRET-KEY-1[a-z0-9]+|age1[a-z0-9]{20,}|fs[adr]_[a-z0-9_-]+|eyJ[a-z0-9_-]+\.[a-z0-9_-]+\.[a-z0-9_-]+)`)
	reBearer = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[a-z0-9._~+/=-]+`)
	rePair   = regexp.MustCompile(`(?i)\b([a-z_-]*(?:password|passwd|passphrase|pwd|secret|token|api[_-]?key|authorization|cookie|session|user_code|device_code)["']?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)
	reMail   = regexp.MustCompile(`(?i)[^\s"'<>()=,;:]+@[^\s"'<>()=,;:]+\.[a-z]{2,}`)
	reURL    = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://|(data|mailto|about|javascript|view-source|file|magnet):)[^\s"'<>]+`)
	reDomain = regexp.MustCompile(`(?i)\b(www\.[^\s"'<>]+|([a-z0-9-]+\.)+(com|org|net|no|se|dk|fi|de|uk|nl|fr|es|it|pl|ch|at|be|eu|us|ca|au|nz|jp|cn|in|br|ru|io|dev|app|info|biz|edu|gov|co|me|tv|ai|xyz)\b([:/][^\s"'<>]*)?)`)
	reIP     = regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}\b|\b([0-9a-fA-F]{1,4}:){4,7}[0-9a-fA-F]{1,4}\b`)
	reLong   = regexp.MustCompile(`[A-Za-z0-9_+=-]{24,}`)
	reULID   = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)
	reWinDir = regexp.MustCompile(`(?i)\b[a-z]:[\\/]+(users|documents and settings)[\\/]+[^\\/"'\r\n:]+`)
	reNixDir = regexp.MustCompile(`/(home|Users)/[^/\s"':]+`)
	reQuoted = regexp.MustCompile(`"([^"\n]*)"|“([^”\n]*)”|«([^»\n]*)»`)
	rePlain  = regexp.MustCompile(`^(~[^"]*|/[^"]*|<[a-z]+>|[\w.+-]*\.(json|jsonlz4|js|sqlite|sqlite-wal|db|lz4|ini|log|dat|xpi|exe|msi|deb)|[a-z0-9_.-]{1,40})$`)
)

// Text cleans what a person wrote themselves: keys, tokens, addresses, folders and names go; their sentences stay.
func (c Cleaner) Text(s string) string {
	s = rePEM.ReplaceAllString(s, "<secret>")
	s = reKeys.ReplaceAllString(s, "<secret>")
	s = reBearer.ReplaceAllString(s, "<secret>")
	s = rePair.ReplaceAllString(s, "${1}<secret>")
	s = reMail.ReplaceAllString(s, "<email>")
	s = reURL.ReplaceAllString(s, "<address>")
	s = c.paths(s)
	s = reDomain.ReplaceAllString(s, "<address>")
	s = reIP.ReplaceAllString(s, "<ip>")
	s = reLong.ReplaceAllStringFunc(s, func(m string) string {
		if reULID.MatchString(m) || !strings.ContainsAny(m, "0123456789") {
			return m
		}
		return "<secret>"
	})
	return c.names(s)
}

// Message cleans a text of the program (a log value, an error): as Text, and what stands in quotes goes too unless it is
// plainly a file, a folder or a fixed word, so that no title or content quoted by an error goes along.
func (c Cleaner) Message(s string) string {
	return reQuoted.ReplaceAllStringFunc(c.Text(s), func(q string) string {
		r := []rune(q)
		if rePlain.MatchString(string(r[1 : len(r)-1])) {
			return q
		}
		return `"…"`
	})
}

func (c Cleaner) paths(s string) string {
	for _, home := range c.Homes {
		if h := strings.TrimRight(home, `/\`); len(h) > 1 {
			for _, v := range []string{h, strings.ReplaceAll(h, `\`, `/`), strings.ReplaceAll(h, `\`, `\\`)} {
				s = strings.ReplaceAll(s, v, "~")
			}
		}
	}
	s = reWinDir.ReplaceAllString(s, "~")
	return reNixDir.ReplaceAllString(s, "~")
}

// word replaces a whole word, in any case.
func word(s, old, by string) string {
	re, err := regexp.Compile(`(?i)(^|[^\p{L}\p{N}])` + regexp.QuoteMeta(old) + `($|[^\p{L}\p{N}])`)
	if err != nil {
		return s
	}
	for i := 0; i < 2; i++ { // twice: two occurrences may share the character between them
		s = re.ReplaceAllString(s, "${1}"+strings.ReplaceAll(by, "$", "$$")+"${2}")
	}
	return s
}

func (c Cleaner) names(s string) string {
	olds := make([]string, 0, len(c.Names))
	for k := range c.Names {
		if len(k) >= 2 {
			olds = append(olds, k)
		}
	}
	sort.Slice(olds, func(i, j int) bool { return len(olds[i]) > len(olds[j]) })
	for _, k := range olds {
		s = word(s, k, c.Names[k])
	}
	users := []string{c.User}
	for _, h := range c.Homes {
		users = append(users, h[strings.LastIndexAny(h, `/\`)+1:])
	}
	for _, u := range users {
		if len(u) >= 3 && u != "root" && u != "home" {
			s = word(s, u, "~")
		}
	}
	return s
}
