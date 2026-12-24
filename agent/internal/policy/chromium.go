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
// rule matches is NOT synced: a Chromium profile holds hundreds of files and settings that are volatile, device-bound
// or encrypted with a machine-bound key, so the policy lists what does sync.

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
func (p *Policy) ClassifyChromiumPref(name string) string {
	if HardExcludedChromiumPref(name) || !chromiumPrefAllowed(name) {
		return Exclude
	}
	if r, _ := firstRule(p.chromiumRules(), "pref", name); r != nil {
		return r.Target
	}
	return Exclude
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

// chromiumAllowedPrefs is the ALLOW-list of settings: a name ending in "." is a subtree, any other is that setting
// (and what lies below it). The policy can only narrow it.
var chromiumAllowedPrefs = []string{
	"bookmark_bar.", "browser.theme.", "browser.custom_chrome_frame", "browser.clear_data.", "webkit.webprefs.",
	"spellcheck.dictionaries", "browser.enable_spellchecking", "translate.enabled", "translate_blocked_languages",
	"search.suggest_enabled", "alternate_error_pages.enabled", "net.network_prediction_options", "safebrowsing.enabled",
	"safebrowsing.enhanced", "enable_do_not_track", "profile.default_content_setting_values.", "profile.cookie_controls_mode",
	"profile.block_third_party_cookies", "profile.password_manager_enabled", "credentials_enable_service",
	"credentials_enable_autosignin", "autofill.profile_enabled", "autofill.credit_card_enabled", "download.prompt_for_download",
}

func chromiumPrefAllowed(name string) bool {
	l := strings.ToLower(name)
	for _, a := range chromiumAllowedPrefs {
		if strings.HasSuffix(a, ".") {
			if strings.HasPrefix(l, a) {
				return true
			}
		} else if l == a || strings.HasPrefix(l, a+".") {
			return true
		}
	}
	return false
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

// HardExcludedChromiumPref lists settings that must never be synced: the ones Chromium protects with a MAC (changing
// them without the MAC makes the browser reset them and show "settings were changed"), account and sign-in state,
// encryption keys and per-device identifiers (DESIGN section 53.3).
func HardExcludedChromiumPref(name string) bool {
	l := strings.ToLower(name)
	if strings.HasSuffix(l, "_encrypted_hash") {
		return true
	}
	for _, pre := range hardChromiumPrefs {
		if l == pre || strings.HasPrefix(l, pre+".") || (strings.HasSuffix(pre, "_") && strings.HasPrefix(l, pre)) { // "x_" = every name starting with it
			return true
		}
	}
	return false
}

// hardChromiumPrefs are whole subtrees (a name or the prefix of a dotted path). The first block is the tracked set of
// Chromium 156 (everything in protection.macs of a fresh profile); the dynamic list read from a profile's own file is
// added by the stage and apply code (chromium.TrackedNames).
var hardChromiumPrefs = []string{
	"protection", "homepage", "homepage_is_newtabpage", "browser.show_home_button", "session.restore_on_startup", "session.startup_urls",
	"default_search_provider_data", "search_provider_overrides", "extensions", "pinned_tabs", "prefs.preference_reset_time",
	"safebrowsing.incidents_sent", "schedule_to_flush_to_disk", "media.storage_id_salt", "media.device_id_salt", "enterprise_signin",
	"account_values", "google", "signin", "sync", "gaia_cookie", "account_tracker_service_last_update", "os_crypt", "profile.info_cache",
	"enterprise_profile_guid", "dual_layer_user_pref_store", "gcm", "invalidation", "oauth2", "brave.sync_v2", "brave.wallet", "brave.rewards",
	"brave.ads", "brave.stats", "brave.p3a", "brave.referral", "brave.brave_vpn", "account_info", "sharing", "media_router",
	"push_messaging", "profile.gaia_", "optimization_guide", "segmentation_platform",
	"privacy_sandbox", "trusted_vault", "vivaldi.sync", "vivaldi.account", "edge.account", "browser.edge_sync", "browser.window_placement", "sessions", "intl.app_locale",
}
