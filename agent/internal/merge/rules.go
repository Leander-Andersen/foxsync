package merge

import (
	"encoding/json"
	"strings"
)

// Rule kinds (DESIGN section 50). Every conflict entry belongs to one; the owner can set a kind to "ask" so that the
// merge still picks a side (the profile keeps working) but the entry needs the owner instead of being resolved
// automatically.
const (
	ModeAuto = "auto"
	ModeAsk  = "ask"
)

// RuleKind describes one kind of rule: what it covers and what the automatic decision is.
type RuleKind struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Rule    string `json:"rule"`    // the automatic decision, one short sentence
	Default string `json:"default"` // ModeAuto or ModeAsk
}

// RuleKinds lists the kinds in display order.
var RuleKinds = []RuleKind{
	{"pref", "Settings", "The newest change wins. A setting removed on one computer and changed on the other is kept: a setting that was reset on purpose can come back.", ModeAuto},
	{"bookmark", "Bookmarks", "Different bookmarks, and different parts of one bookmark, combine. The same bookmark (same id) changed on both: the newest title and address win. Two bookmarks added independently are two bookmarks, even for the same page. A bookmark changed on one computer and deleted on the other is kept, so a deleted bookmark can come back.", ModeAuto},
	{"look", "Profile look (icon and theme)", "The icon and the theme combine; if both computers changed the same one, the newest change wins.", ModeAuto},
	{"extension", "Add-ons and their settings", "Each add-on setting is decided on its own: the newest change wins. A newer add-on file brings its own version. An add-on removed on one computer and changed on the other is kept, so an add-on you uninstalled can come back.", ModeAuto},
	{"extension-data", "Add-on data (what an add-on stores)", "The newest copy wins, on all computers. The last three other copies are kept for up to 90 days, and you can switch to one.", ModeAuto},
	{"keyed-json", "Containers and file handlers", "Each container and each handler is decided on its own; the newest change wins.", ModeAuto},
	{"file", "Other files", "The newest file wins.", ModeAuto},
	{"database", "Database files (.sqlite, .db)", "The newest copy wins, on all computers. The last three other copies are kept for up to 90 days, and you can switch to one.", ModeAuto},
}

// RuleKindOf maps a conflict entry to its rule kind ("" = none, such as the history union).
func RuleKindOf(kind, key string) string {
	switch kind {
	case "pref", "bookmark", "look", "keyed-json", "extension":
		return kind
	case "extension-file":
		if strings.HasSuffix(key, ".xpi") {
			return "extension"
		}
		return "extension-data"
	case "file":
		if isDatabase(key) {
			return "database"
		}
		return "file"
	}
	return ""
}

func isDatabase(key string) bool {
	k := strings.ToLower(key)
	for _, s := range []string{".sqlite", ".sqlite3", ".db", ".sqlite-wal", ".sqlite-shm"} {
		if strings.HasSuffix(k, s) {
			return true
		}
	}
	return false
}

// RuleText returns the automatic rule of a rule kind.
func RuleText(kind string) string {
	for _, k := range RuleKinds {
		if k.Kind == kind {
			return k.Rule
		}
	}
	return ""
}

// ValidRuleKind says whether kind is one of RuleKinds.
func ValidRuleKind(kind string) bool {
	for _, k := range RuleKinds {
		if k.Kind == kind {
			return true
		}
	}
	return false
}

// Mode returns "auto" or "ask" for a rule kind, given the owner's settings (kind -> mode; absent = the default).
func Mode(settings map[string]string, kind string) string {
	if v := settings[kind]; v == ModeAuto || v == ModeAsk {
		return v
	}
	for _, k := range RuleKinds {
		if k.Kind == kind {
			return k.Default
		}
	}
	return ModeAsk
}

// canon is a stable string of a value, used to break ties between two changes made at the same second: the same
// winner whichever computer merges.
func canonVal(v any) string {
	if raw, ok := v.(json.RawMessage); ok {
		return compact(raw)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// newest says whether the local change wins: the later change time; at equal time the larger canonical value, so
// every computer picks the same winner whichever of them does the merge.
func newest(lAt, rAt int64, lv, rv any) bool {
	if lAt != rAt {
		return lAt > rAt
	}
	return canonVal(lv) >= canonVal(rv)
}
