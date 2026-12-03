// Package policy loads and evaluates the sync classification policy (policy/default.json).
//
// Rules are ordered and the first match wins. Matching ignores letter case. A rule's Match is "<kind>:<glob>" where kind is
// pref, file or ext. Prefs and extension ids use a glob where "*" matches anything; file paths are
// slash separated relative to the profile dir, "*" does not cross "/", "**" does, and "**/" also
// matches zero directories.
//
// On top of whatever the (server supplied) policy says, HardExcluded enforces the credential and
// session-data exclusions from DESIGN section 1 in code, so a bad or hostile policy can never make
// the agent read or upload them.
package policy

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

//go:generate cp ../../../policy/default.json default.json

//go:embed default.json
var embedded []byte

// Targets.
const (
	Common  = "common"
	Native  = "native"
	Exclude = "exclude"
)

type Retention struct {
	KeepAllDays   int `json:"keep_all_days"`
	KeepDailyDays int `json:"keep_daily_days"`
}

type Rule struct {
	Match   string `json:"match"`
	Target  string `json:"target"`
	Handler string `json:"handler,omitempty"`
	Comment string `json:"comment,omitempty"`

	kind string
	glob string
	re   *regexp.Regexp
}

type Policy struct {
	Version   int       `json:"version"`
	Retention Retention `json:"retention"`
	// AutoUpdate lets the owner stop agent self-update rollouts centrally (daemon only; an explicit
	// `foxsync update` still works). Absent = true.
	AutoUpdate *bool  `json:"auto_update,omitempty"`
	Rules      []Rule `json:"rules"`
}

// AutoUpdateEnabled reports whether the daemon may self-update (default true).
func (p *Policy) AutoUpdateEnabled() bool { return p == nil || p.AutoUpdate == nil || *p.AutoUpdate }

// Result of classifying a file or extension.
type Result struct {
	Target  string
	Handler string
}

// EmbeddedBytes returns the build-time copy of policy/default.json.
func EmbeddedBytes() []byte { return embedded }

// Embedded returns the compiled-in default policy. It panics only if the build is broken.
func Embedded() *Policy {
	p, err := Parse(embedded)
	if err != nil {
		panic("embedded policy invalid: " + err.Error())
	}
	return p
}

func Parse(b []byte) (*Policy, error) {
	if len(b) > 1<<20 {
		return nil, errors.New("policy too large")
	}
	var p Policy
	dec := json.NewDecoder(strings.NewReader(string(b)))
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("policy json: %w", err)
	}
	if p.Version < 1 {
		return nil, errors.New("policy: bad version")
	}
	if len(p.Rules) == 0 || len(p.Rules) > 5000 {
		return nil, errors.New("policy: bad rule count")
	}
	for i := range p.Rules {
		r := &p.Rules[i]
		kind, glob, ok := strings.Cut(r.Match, ":")
		if !ok || glob == "" || len(glob) > 512 {
			return nil, fmt.Errorf("policy rule %d: bad match %q", i, r.Match)
		}
		switch kind {
		case "pref", "file", "ext":
		default:
			return nil, fmt.Errorf("policy rule %d: bad kind %q", i, kind)
		}
		switch r.Target {
		case Common, Native, Exclude:
		default:
			return nil, fmt.Errorf("policy rule %d: bad target %q", i, r.Target)
		}
		re, err := compileGlob(kind, glob)
		if err != nil {
			return nil, fmt.Errorf("policy rule %d: %w", i, err)
		}
		r.kind, r.glob, r.re = kind, glob, re
	}
	return &p, nil
}

func compileGlob(kind, glob string) (*regexp.Regexp, error) {
	var sb strings.Builder
	// Case-insensitive (PF-10): Firefox writes the same kind of pref or file in mixed case
	// (browser.safebrowsing.provider.*.lastupdatetime vs *.lastUpdateTime, Telemetry.ShutdownTime.txt).
	sb.WriteString("(?i)^")
	if kind != "file" {
		for _, r := range glob {
			if r == '*' {
				sb.WriteString(".*")
			} else {
				sb.WriteString(regexp.QuoteMeta(string(r)))
			}
		}
	} else {
		for i := 0; i < len(glob); {
			switch {
			case strings.HasPrefix(glob[i:], "**/"):
				sb.WriteString("(?:.*/)?")
				i += 3
			case strings.HasPrefix(glob[i:], "**"):
				sb.WriteString(".*")
				i += 2
			case glob[i] == '*':
				sb.WriteString("[^/]*")
				i++
			case glob[i] == '?':
				sb.WriteString("[^/]")
				i++
			default:
				sb.WriteString(regexp.QuoteMeta(string(glob[i])))
				i++
			}
		}
	}
	sb.WriteString("$")
	return regexp.Compile(sb.String())
}

// literalPrefix is the part of a file glob before its first wildcard.
func literalPrefix(glob string) string {
	if i := strings.IndexAny(glob, "*?"); i >= 0 {
		return glob[:i]
	}
	return glob
}

func (p *Policy) first(kind, s string) (*Rule, int) {
	for i := range p.Rules {
		r := &p.Rules[i]
		if r.kind == kind && r.re.MatchString(s) {
			return r, i
		}
	}
	return nil, -1
}

// ClassifyFile classifies a profile-relative slash path. Hard exclusions win over the policy;
// files no rule matches are native.
func (p *Policy) ClassifyFile(rel string) Result {
	if HardExcluded(rel) {
		return Result{Target: Exclude}
	}
	if r, _ := p.first("file", rel); r != nil {
		return Result{Target: r.Target, Handler: r.Handler}
	}
	return Result{Target: Native}
}

// ClassifyPref returns the layer for a pref name (first matching pref: rule, default common).
func (p *Policy) ClassifyPref(name string) string {
	if HardExcludedPref(name) {
		return Exclude
	}
	if r, _ := p.first("pref", name); r != nil {
		return r.Target
	}
	return Common
}

// ClassifyExt returns the target for an extension id (first matching ext: rule, default common).
func (p *Policy) ClassifyExt(id string) Result {
	if r, _ := p.first("ext", id); r != nil {
		return Result{Target: r.Target, Handler: r.Handler}
	}
	return Result{Target: Common}
}

// PruneDir reports whether a whole directory can be skipped while walking a profile: the first
// rule matching anything inside it is an exclude "<dir>/**" style rule and no earlier non-exclude
// rule could match something below it. This is purely an optimisation; every file that is walked
// is still classified individually.
func (p *Policy) PruneDir(rel string) bool {
	if HardExcluded(rel+"/x") && HardExcludedDirOnly(rel) {
		return true
	}
	probe := rel + "/\x01probe"
	r, idx := p.first("file", probe)
	if r == nil || r.Target != Exclude || !strings.HasSuffix(r.glob, "/**") {
		return false
	}
	for i := 0; i < idx; i++ {
		e := &p.Rules[i]
		if e.kind != "file" || e.Target == Exclude {
			continue
		}
		lp := strings.ToLower(literalPrefix(e.glob)) // rules match case-insensitively
		d := strings.ToLower(rel) + "/"
		if strings.HasPrefix(lp, d) || strings.HasPrefix(d, lp) {
			return false
		}
	}
	return true
}

var hardBase = []*regexp.Regexp{
	regexp.MustCompile(`^logins(-backup)?\.json`),
	regexp.MustCompile(`^logins\.db`),          // Firefox 153 keeps saved passwords here (+ -wal/-shm/-journal)
	regexp.MustCompile(`^[0-9a-f]{8}\.sqlite`), // selectable-profiles store id file: device-local
	regexp.MustCompile(`^key[34]\.db`),
	regexp.MustCompile(`^cert[89]\.db`),
	regexp.MustCompile(`^pkcs11\.txt$`),
	regexp.MustCompile(`^cookies\.sqlite`),
	regexp.MustCompile(`^formhistory\.sqlite`),
	regexp.MustCompile(`^sessionstore`),
	regexp.MustCompile(`^sessionCheckpoints\.json$`),
	regexp.MustCompile(`^autofill-?profiles\.json$`),
	regexp.MustCompile(`^signedInUser\.json$`),
	regexp.MustCompile(`^webappsstore\.sqlite`),
	regexp.MustCompile(`^(lock|\.parentlock|parent\.lock)$`),
}

// HardExcluded enforces DESIGN section 1: credentials, session data, website storage (except
// extension storage), lock files and SQLite WAL/SHM side files are never synced, no matter
// what the policy says.
func HardExcluded(rel string) bool {
	base := path.Base(rel)
	for _, re := range hardBase {
		if re.MatchString(base) {
			return true
		}
	}
	if strings.HasSuffix(base, "-wal") || strings.HasSuffix(base, "-shm") || strings.HasSuffix(base, ".sqlite-journal") {
		return true
	}
	first, _, _ := strings.Cut(rel, "/")
	if first == "sessionstore-backups" {
		return true
	}
	if first == "storage" {
		// only extension storage may be synced: storage/default/moz-extension+++<uuid>/...
		parts := strings.Split(rel, "/")
		if len(parts) >= 4 && parts[1] == "default" && strings.HasPrefix(parts[2], "moz-extension+++") {
			return false
		}
		return true
	}
	return false
}

// HardExcludedDirOnly: directories that can be pruned outright (never contain syncable files).
func HardExcludedDirOnly(rel string) bool {
	return rel == "sessionstore-backups"
}

// HardExcludedPref lists prefs that carry account/session state.
func HardExcludedPref(name string) bool {
	return strings.HasPrefix(name, "identity.fxaccounts.") || strings.HasPrefix(name, "services.sync.") ||
		strings.HasPrefix(name, "toolkit.profiles.")
}

// IsSQLiteName says whether a path should be snapshotted through the SQLite backup path.
func IsSQLiteName(rel string) bool {
	b := path.Base(rel)
	return strings.HasSuffix(b, ".sqlite") || strings.HasSuffix(b, ".sqlite3") || strings.HasSuffix(b, ".db")
}
