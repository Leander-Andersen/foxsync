package policy

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"sync"
)

// The Chromium family (DESIGN section 53). Files are relative to the profile folder (Default, Profile 1, ...);
// settings are the dotted paths of the Preferences file (see package chromium). Unlike the Firefox side, what no
// rule matches is NOT synced among the files: a Chromium profile holds hundreds of them that are volatile, device-bound
// or encrypted with a machine-bound key. Settings are the other way round, see chromium_block.go.

func (p *Policy) compileChromium() error {
	if len(p.ChromiumRules) > 2000 {
		return fmt.Errorf("policy: bad chromium rule count")
	}
	for i := range p.ChromiumRules {
		r := &p.ChromiumRules[i]
		kind, glob, ok := strings.Cut(r.Match, ":")
		if !ok || glob == "" || len(glob) > 512 {
			return fmt.Errorf("policy chromium rule %d: bad match %q", i, r.Match)
		}
		if kind != "file" && kind != "pref" {
			return fmt.Errorf("policy chromium rule %d: bad kind %q", i, kind)
		}
		switch r.Target {
		case Common, Native, Exclude:
		default:
			return fmt.Errorf("policy chromium rule %d: bad target %q", i, r.Target)
		}
		re, err := compileGlob(kind, glob)
		if err != nil {
			return fmt.Errorf("policy chromium rule %d: %w", i, err)
		}
		r.kind, r.glob, r.re = kind, glob, re
	}
	return nil
}

// chromiumRules is the policy's own list, else the built-in one (a server policy of an older version without the list).
func (p *Policy) chromiumRules() []Rule {
	if p != nil && len(p.ChromiumRules) > 0 {
		return p.ChromiumRules
	}
	return embeddedPolicy().ChromiumRules
}

var (
	embeddedOnce   sync.Once
	embeddedParsed *Policy
)

func embeddedPolicy() *Policy {
	embeddedOnce.Do(func() { embeddedParsed = Embedded() })
	return embeddedParsed
}

func firstRule(rules []Rule, kind, s string) (*Rule, int) {
	for i := range rules {
		r := &rules[i]
		if r.kind == kind && r.re.MatchString(s) {
			return r, i
		}
	}
	return nil, -1
}

// ClassifyChromiumFile classifies a profile-relative slash path of a Chromium-family profile. The hard exclusions win
// over the policy; a file no rule matches is excluded.
func (p *Policy) ClassifyChromiumFile(rel string) Result {
	if HardExcludedChromium(rel) || !chromiumFileAllowed(rel) {
		return Result{Target: Exclude}
	}
	if r, _ := firstRule(p.chromiumRules(), "file", rel); r != nil {
		return Result{Target: r.Target, Handler: r.Handler}
	}
	return Result{Target: Exclude}
}

// ClassifyChromiumPref classifies a setting (dotted path of the Preferences file): the layer it travels in, or exclude.
// The hard block list (ChromiumActs included) wins, then the policy's first pref: rule; what neither says travels, in the shared layer when the
// name is Chromium's own and else only between the same browser (DESIGN section 118). The value is judged separately
// (ChromiumValueBlocked).
func (p *Policy) ClassifyChromiumPref(name string) string {
	if HardExcludedChromiumPref(name) {
		return Exclude
	}
	rules := p.chromiumRules()
	if r, _ := firstRule(rules, "pref", name); r != nil && r.glob != "*" && !(chromiumFreed[name] && r.Target == Exclude && strings.Contains(r.glob, "*")) {
		return r.Target // "pref:*" closed the safe list of policies before version 3: it says nothing about this agent
	}
	if ChromiumShared(name) {
		return Common
	}
	return Native
}

// PruneChromiumDir reports whether a whole directory can be skipped while walking a Chromium profile: it is a hard
// excluded one, or no rule that syncs anything could match a file inside it.
func (p *Policy) PruneChromiumDir(rel string) bool {
	first, _, _ := strings.Cut(rel, "/")
	if hardChromiumName(first) {
		return true
	}
	d := strings.ToLower(rel) + "/"
	for _, r := range p.chromiumRules() {
		if r.kind != "file" || r.Target == Exclude {
			continue
		}
		lp := strings.ToLower(literalPrefix(r.glob))
		if strings.HasPrefix(lp, d) || strings.HasPrefix(d, lp) {
			return false
		}
	}
	return true
}

// allowChromiumExtensions: Extensions/** may sync only when extension registration is solved (DESIGN section 53.7).
const allowChromiumExtensions = false

// chromiumAllowedFiles is the code-level ALLOW-list of the Chromium family: these files, at the top of the profile folder,
// are the only ones that can ever sync. The policy can only narrow it (a rule cannot add a file), and the deny-list below
// stays as a second layer.
var chromiumAllowedFiles = map[string]bool{"Bookmarks": true, "Preferences": true, "History": true, "Custom Dictionary.txt": true}

func chromiumFileAllowed(rel string) bool {
	rel = strings.TrimPrefix(rel, "./")
	if chromiumAllowedFiles[rel] {
		return true
	}
	return allowChromiumExtensions && strings.HasPrefix(rel, "Extensions/")
}

// Names (files or directories at the top of the profile folder) that are credentials, cookies, autofill, sessions, site
// storage, caches, or protected by the browser with machine-bound keys or MACs. Case-insensitive regular expressions.
var hardChromiumNames = []string{
	`login data.*`, `cookies.*`, `web data.*`, `account web data.*`, `affiliation database.*`,
	`network`, `network action predictor.*`, `network persistent state`, `transportsecurity`, `reporting and nel.*`,
	`trust tokens.*`, `origin bound certs.*`,
	`sessions`, `session storage`, `current session`, `current tabs`, `last session`, `last tabs`, `sessions_encrypted`,
	`local storage`, `indexeddb`, `service worker`, `file system`, `databases`, `blob_storage`, `storage`, `webstorage`,
	`shared_proto_db`, `platform notifications`, `quotamanager.*`, `extension cookies.*`, `extension state`, `extension rules`,
	`extension scripts`, `local extension settings`, `sync extension settings`, `sync app settings`, `sync data.*`, `account sync data`,
	`cache`, `code cache`, `gpucache`, `dawncache`, `dawngraphitecache`, `dawnwebgpucache`, `grshadercache`, `shadercache`, `gcm store`,
	`download service`, `budgetdatabase`, `media cache`, `media history.*`, `clientcertificates`, `webrtc logs`, `crashpad`, `crash reports`,
	`secure preferences.*`, `preferences\.bak`, `local state`, `bookmarks\.bak`, `accountbookmarks.*`, `bookmarkmergedsurfaceordering`,
	`lock`, `log`, `log\.old`, `singleton.*`, `\.org\.chromium\..*`,
	`trusted_vault\.pb`, `mediadevicesalts.*`, `shared dictionary`, `sharedstorage.*`, `accounts`, `dips.*`, `interest groups.*`,
	`conversions.*`, `favicons.*`, `top sites.*`, `shortcuts.*`, `visited links.*`, `affiliation database.*`, `heavy_ad_intervention_opt_out\.db.*`,
	`account_info.*`, `bookmarkmergedsurfaceordering`, `segmentation platform`, `optimizationhints`, `optimization_guide.*`,
}

// Suffixes of files that are never synced wherever they are: lock files, temporary files, database side files.
var hardChromiumSuffixes = []string{".lock", ".tmp", "-journal", "-wal", "-shm"}

var hardChromiumRE = func() []*regexp.Regexp {
	var out []*regexp.Regexp
	for _, n := range hardChromiumNames {
		out = append(out, regexp.MustCompile(`(?i)^`+n+`$`))
	}
	return out
}()

func hardChromiumName(n string) bool {
	for _, re := range hardChromiumRE {
		if re.MatchString(n) {
			return true
		}
	}
	return false
}

// HardExcludedChromium enforces the never-synced list of DESIGN section 53.4 in code: credentials (Login Data*),
// cookies, autofill (Web Data), Network/, sessions (Sessions/, Current/Last Session and Tabs), site storage
// (Local Storage, IndexedDB, Service Worker, ...), caches, Secure Preferences (its MACs), Local State (os_crypt keys),
// Sync Data, lock files and database side files. A policy cannot include them.
func HardExcludedChromium(rel string) bool {
	rel = strings.TrimPrefix(rel, "./")
	if TempName(rel) {
		return true
	}
	for _, el := range strings.Split(rel, "/") { // every element, not only the first: a secret in a folder of an allowed name
		if hardChromiumName(el) {
			return true
		}
	}
	base := strings.ToLower(path.Base(rel))
	for _, suf := range hardChromiumSuffixes {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	return false
}
