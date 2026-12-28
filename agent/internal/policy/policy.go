// Package policy loads and evaluates the sync classification policy (policy/default.json).
//
// Rules are ordered and the first match wins. Matching ignores letter case. A rule's Match is "<kind>:<glob>" where kind is
// pref, file or ext. Prefs and extension ids use a glob where "*" matches anything; file paths are
// slash separated relative to the profile dir, "*" does not cross "/", "**" does, and "**/" also
// matches zero directories.
//
// A fourth kind, extidb, excludes named IndexedDB databases of an extension: "extidb:<ext id glob>/<database name>"
// (target exclude only). Firefox names the database files <hash of the name><scrambled name>.sqlite (plus a
// <same>.files/ directory for large values), so the rule matches the hash prefix, computed from the name (PF-3).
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
	"strconv"
	"strings"
	"unicode/utf16"
)

//go:generate cp ../../../policy/default.json default.json

//go:embed default.json
var embedded []byte

// Targets.
const (
	Common = "common"
	Native = "native"
	// Mapped is the layer of settings that some browsers of the Chromium family share under a name of their own
	// (DESIGN section 119).
	Mapped  = "mapped"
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
	// extidb rules: the database name and the decimal hash Firefox puts in front of its file name.
	dbName string
	dbHash string
}

// DBName is the IndexedDB database an extidb rule excludes ("" for other kinds).
func (r *Rule) DBName() string { return r.dbName }

type Policy struct {
	Version   int       `json:"version"`
	Retention Retention `json:"retention"`
	// AutoUpdate lets the owner stop agent self-update rollouts centrally (daemon only; an explicit
	// `foxsync update` still works). Absent = true.
	AutoUpdate *bool  `json:"auto_update,omitempty"`
	Rules      []Rule `json:"rules"`
	// ChromiumRules classify the files and settings of Chromium-family profiles (DESIGN section 53). A separate list,
	// so that the Firefox rules and their order are untouched and 0.10.x agents (which ignore unknown fields) keep
	// reading the policy. Rule kinds are "file" and "pref"; what no rule matches is excluded.
	ChromiumRules []Rule `json:"chromium_rules,omitempty"`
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
	if err := p.compileChromium(); err != nil {
		return nil, err
	}
	for i := range p.Rules {
		r := &p.Rules[i]
		kind, glob, ok := strings.Cut(r.Match, ":")
		if !ok || glob == "" || len(glob) > 512 {
			return nil, fmt.Errorf("policy rule %d: bad match %q", i, r.Match)
		}
		switch kind {
		case "pref", "file", "ext", "extidb":
		default:
			return nil, fmt.Errorf("policy rule %d: bad kind %q", i, kind)
		}
		switch r.Target {
		case Common, Native, Exclude:
		default:
			return nil, fmt.Errorf("policy rule %d: bad target %q", i, r.Target)
		}
		if kind == "extidb" {
			if r.Target != Exclude {
				return nil, fmt.Errorf("policy rule %d: extidb rules can only exclude", i)
			}
			if err := r.compileExtDB(glob); err != nil {
				return nil, fmt.Errorf("policy rule %d: %w", i, err)
			}
			r.kind, r.glob = kind, glob
			continue
		}
		re, err := compileGlob(kind, glob)
		if err != nil {
			return nil, fmt.Errorf("policy rule %d: %w", i, err)
		}
		r.kind, r.glob, r.re = kind, glob, re
	}
	return &p, nil
}

// compileExtDB parses "<ext id glob>/<database name>" of an extidb rule.
func (r *Rule) compileExtDB(glob string) error {
	i := strings.LastIndex(glob, "/")
	if i <= 0 || i == len(glob)-1 {
		return fmt.Errorf("extidb needs <extension id>/<database name>, got %q", glob)
	}
	idGlob, name := glob[:i], glob[i+1:]
	if strings.ContainsAny(name, "*?") || name[0] >= '0' && name[0] <= '9' {
		return fmt.Errorf("extidb: bad database name %q", name)
	}
	re, err := compileGlob("ext", idGlob)
	if err != nil {
		return err
	}
	r.re, r.dbName, r.dbHash = re, name, IDBNameHash(name)
	return nil
}

// IDBNameHash is the decimal prefix of a Firefox IndexedDB file name: HashString (the golden-ratio
// hash: rotate left 5, xor the code unit, multiply by 0x9E3779B9) over the UTF-16 code units of the
// database name. Verified against webExtensions-storage-local -> 3647222921wleabcEoxlt-eengsairo.sqlite.
func IDBNameHash(name string) string {
	var h uint32
	for _, c := range utf16.Encode([]rune(name)) {
		h = (h<<5 | h>>27) ^ uint32(c)
		h *= 0x9E3779B9
	}
	return strconv.FormatUint(uint64(h), 10)
}

// ExtDBRule returns the extidb rule that excludes rel for extension extID, or nil. rel is the slash
// path below the extension's origin directory (storage/default/moz-extension+++<uuid>[^attrs]/): the
// database file "idb/<hash><scrambled name>.sqlite" with its -wal/-shm/-journal side files, or anything in
// "idb/<hash><scrambled name>.files/".
func (p *Policy) ExtDBRule(extID, rel string) *Rule {
	if p == nil {
		return nil
	}
	dir, rest, ok := strings.Cut(rel, "/")
	if !ok || !strings.EqualFold(dir, "idb") {
		return nil
	}
	file, below, nested := strings.Cut(rest, "/")
	lf := strings.ToLower(file)
	switch {
	case nested && below != "" && strings.HasSuffix(lf, ".files"):
	case !nested && (strings.HasSuffix(lf, ".sqlite") || strings.Contains(lf, ".sqlite-")):
	default:
		return nil
	}
	for i := range p.Rules {
		r := &p.Rules[i]
		if r.kind != "extidb" || !strings.HasPrefix(file, r.dbHash) || !r.re.MatchString(extID) {
			continue
		}
		// the character after the hash starts the scrambled name (never "." or a digit: that would be a longer hash or no name)
		if tail := file[len(r.dbHash):]; tail != "" && tail[0] != '.' && (tail[0] < '0' || tail[0] > '9') {
			return r
		}
	}
	return nil
}

// HasExtDBRules reports whether any extidb rule exists (lets callers skip work).
func (p *Policy) HasExtDBRules() bool {
	if p == nil {
		return false
	}
	for i := range p.Rules {
		if p.Rules[i].kind == "extidb" {
			return true
		}
	}
	return false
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
// files no rule matches are not synced.
func (p *Policy) ClassifyFile(rel string) Result {
	if PasswordManagerPath(rel) {
		return Result{Target: Exclude}
	}
	return p.ClassifyForBackup(rel)
}

// ClassifyForBackup is ClassifyFile without the exclusion of password manager data (section 61): the copy taken before
// a restore stays on this computer, so it holds that data too. Never use it for anything that is uploaded.
func (p *Policy) ClassifyForBackup(rel string) Result {
	if hardExcludedFile(rel) {
		return Result{Target: Exclude}
	}
	if r, _ := p.first("file", rel); r != nil {
		return Result{Target: r.Target, Handler: r.Handler}
	}
	return Result{Target: Exclude}
}

// Reach is the layer of what a link at rel may stand for: the file of that name, or files below a folder of that name;
// Exclude when the policy syncs neither.
func (p *Policy) Reach(rel string) string {
	if r := p.ClassifyFile(rel); r.Target != Exclude {
		return r.Target
	}
	if PasswordManagerPath(rel) || p.PruneDir(rel) {
		return Exclude
	}
	d := strings.ToLower(rel) + "/"
	for i := range p.Rules {
		e := &p.Rules[i]
		if e.kind != "file" || e.Target == Exclude {
			continue
		}
		lp := strings.ToLower(literalPrefix(e.glob))
		if strings.HasPrefix(lp, d) || lp != "" && strings.HasSuffix(e.glob, "**") && strings.HasPrefix(d, lp) {
			return e.Target
		}
	}
	return Exclude
}

// Named says whether something says what a profile file is: a hard exclusion or a file rule other than the catch-all
// "file:**". What is not named is not synced, and doctor lists it so that new browser files are noticed (section 72).
func (p *Policy) Named(rel string) bool {
	if HardExcluded(rel) {
		return true
	}
	r, _ := p.first("file", rel)
	return r != nil && r.glob != "**"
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
	regexp.MustCompile(`^autofill\.db`),            // Firefox 162: addresses and cards
	regexp.MustCompile(`^lockstore\.keys\.sqlite`), // key store
	regexp.MustCompile(`^synced-tabs\.db`),         // session data of other devices
	regexp.MustCompile(`^credentialstate\.sqlite`),
	regexp.MustCompile(`^networkGeolocationCache\.json$`),
	regexp.MustCompile(`^webappsstore\.sqlite`),
	regexp.MustCompile(`^(lock|\.parentlock|parent\.lock)$`),
}

// HardExcluded enforces DESIGN section 1: credentials, session data, website storage (except
// extension storage), password manager data (section 61), lock files and SQLite WAL/SHM side
// files are never synced, no matter what the policy says.
func HardExcluded(rel string) bool {
	return PasswordManagerPath(rel) || hardExcludedFile(rel)
}

// hardExcludedFile is HardExcluded without the password manager data.
func hardExcludedFile(rel string) bool {
	if TempName(rel) {
		return true
	}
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
			return LocalExtStorage(strings.Join(parts[3:], "/"))
		}
		return true
	}
	return BrowserOwnFile(rel)
}

// LocalExtStorage: the add-on's private file system (OPFS). Its ids are computed from the add-on's UUID of this profile, so
// a copy is unreadable on any other computer and kills the one that was there (DESIGN section 63).
func LocalExtStorage(below string) bool { return strings.HasPrefix(below, "fs/") }

// BrowserOwnFile: caches and registrations that only fit the profile that made them (DESIGN section 63).
func BrowserOwnFile(rel string) bool {
	switch rel {
	case "serviceworker.txt", "breach-alerts.db", "broadcast-listeners.json":
		return true
	}
	return strings.HasPrefix(rel, "extension-dnr/") || strings.HasPrefix(rel, "activity-stream.") && strings.HasSuffix(rel, ".json")
}

// TempPrefix starts the names of the files and folders a restore puts new content together in. A restore that was cut
// off leaves them behind; they never belong to a profile.
const TempPrefix = ".foxsync-tmp-"

// TempName says whether the slash path rel is such a file or lies in such a folder.
func TempName(rel string) bool {
	return strings.HasPrefix(rel, TempPrefix) || strings.Contains(rel, "/"+TempPrefix)
}

// HardExcludedDirOnly: directories that can be pruned outright (never contain syncable files).
func HardExcludedDirOnly(rel string) bool {
	return rel == "sessionstore-backups"
}

// SeedPref: which migrations the profile's settings have been through. The snapshot carries the value of whoever
// committed it, it is never compared or merged, and only a profile that has none takes it: without it Firefox takes a
// joining profile for a new one and never converts the older settings (DESIGN section 72).
func SeedPref(name string) bool {
	return name == "browser.migration.version" || name == "pdfjs.migrationVersion"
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
