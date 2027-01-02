package policy

// The block list of the Chromium family's settings (DESIGN section 118). Every setting of the Preferences file travels
// unless something here, or a rule of the policy, says no. What is here is never synced whatever the policy says:
// secrets, identifiers, accounts, payment and form data, what lives in other files or has its own code, local paths,
// windows and usage statistics. Any doubt is "blocked". Choices that change by themselves are the policy's business
// (the pref: rules of default.json).

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// chromiumFirstList is what travelled before the block list: a name ending in "." is a subtree, any other is that
// setting (and what lies below it). These are known to be plain choices, so the word rules below do not apply to them,
// and they are what an older agent still syncs.
var chromiumFirstList = []string{
	"bookmark_bar.", "browser.theme.", "browser.custom_chrome_frame", "browser.clear_data.", "webkit.webprefs.",
	"spellcheck.dictionaries", "browser.enable_spellchecking", "translate.enabled", "translate_blocked_languages",
	"search.suggest_enabled", "alternate_error_pages.enabled", "net.network_prediction_options", "safebrowsing.enabled",
	"safebrowsing.enhanced", "enable_do_not_track", "profile.default_content_setting_values.", "profile.cookie_controls_mode",
	"profile.block_third_party_cookies", "profile.password_manager_enabled", "credentials_enable_service",
	"credentials_enable_autosignin", "autofill.profile_enabled", "autofill.credit_card_enabled", "download.prompt_for_download",
}

// ChromiumFirstList says whether a setting travelled before the block list.
func ChromiumFirstList(name string) bool {
	l := strings.ToLower(name)
	for _, a := range chromiumFirstList {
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

// hardChromiumPrefs are whole subtrees: a name, or every name starting with an entry that ends in "_".
var hardChromiumPrefs = []string{
	// protected by the browser with a MAC (protection.macs of a fresh profile; the stage and apply code also reads the
	// list of the very file, chromium.TrackedNames)
	"protection", "homepage", "homepage_is_newtabpage", "browser.show_home_button", "session.restore_on_startup", "session.startup_urls",
	"default_search_provider", "default_search_provider_data", "search_provider_overrides", "extensions", "pinned_tabs", "prefs",
	"safebrowsing.incidents_sent", "schedule_to_flush_to_disk", "media.storage_id_salt", "media.device_id_salt",
	// accounts, sign-in, sync, keys
	"account_values", "google", "signin", "sync", "gaia_cookie", "account_info", "account_tracker_service_last_update", "os_crypt",
	"profile.info_cache", "enterprise_profile_guid", "enterprise_signin", "enterprise", "dual_layer_user_pref_store", "gcm", "invalidation",
	"oauth2", "sharing", "push_messaging", "profile.gaia_", "trusted_vault", "webauthn", "password_manager", "credentials", "payments",
	"autofill", "signed_in", "supervised_user", "child_user", "incognito_tracked",
	// what the browser keeps about this profile's owner, sites and use
	"profile.name", "profile.avatar_index", "profile.managed", "profile.content_settings", "partition", "sessions", "tab_groups",
	"saved_tab_groups", "web_apps", "custom_handlers", "media_router", "media.engagement", "optimization_guide", "segmentation_platform",
	"privacy_sandbox", "in_product_help", "ukm", "uma", "variations", "user_experience_metrics", "domain_diversity",
	// bound to this computer
	"browser.window_placement", "browser.app_window_placement", "intl.app_locale", "download.default_directory", "savefile",
	"selectfile", "printing", "proxy", "devtools",
	// the browsers' own accounts, money and statistics
	"brave.sync_v2", "brave.wallet", "brave.rewards", "brave.ads", "brave.stats", "brave.p3a", "brave.referral", "brave.brave_vpn",
	"brave.skus", "brave.ai_chat.premium", "skus", "vivaldi.sync", "vivaldi.account", "vivaldi.mail", "vivaldi.calendar",
	"edge.account", "browser.edge_sync", "edge_wallet", "edge_vpn", "opera.account", "opera.sync",
	// foxsync's own items: they are made and applied by their own code, never taken from the file
	"foxsync",
}

// chromiumSecretWords: a name with one of these words (split at dots, underscores, hyphens and capital letters) may
// hold a secret, an identifier, payment or form data, a local path, a window position or a statistic.
var chromiumSecretWords = wordSet(`password passwords passwd passphrase passkey passkeys token tokens secret secrets key keys apikey
	salt nonce hash hashes mac macs encrypted encryption cipher crypt cookie cookies auth oauth credential credentials login logins
	signin account accounts gaia obfuscated sync email mail username user users subscription subscriptions endpoint registration
	keystore canary oauth2 session sessions certificate certificates cert certs pin wallet vpn payment payments billing card cards iban cvc address addresses phone birthday
	id ids guid guids uuid uuids client device devices serial hardware fingerprint path paths dir dirs directory directories folder folders
	filename filepath printer printers display displays monitor screen placement bounds position geometry
	metrics metric stats statistics telemetry ukm uma histogram report reports reporting engagement usage history visit visits visited recent recently`)

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// nameWords splits a setting name into its words, lower case: at dots, underscores, hyphens and spaces, and where a
// small letter is followed by a capital one.
func nameWords(name string) []string {
	var out []string
	var w []rune
	flush := func() {
		if len(w) > 0 {
			out = append(out, strings.ToLower(string(w)))
			w = w[:0]
		}
	}
	prev := rune(0)
	for _, r := range name {
		switch {
		case r == '.' || r == '_' || r == '-' || r == ' ' || r == '/' || r == ':':
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			w = append(w, r)
		default:
			w = append(w, r)
		}
		prev = r
	}
	flush()
	return out
}

var (
	chromiumExtID = regexp.MustCompile(`(^|[^a-z])[a-p]{32}($|[^a-z])`)
	chromiumGUID  = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	longHex       = regexp.MustCompile(`(?i)(^|[^0-9a-z])[0-9a-f]{24,}($|[^0-9a-z])`)
	longDigits    = regexp.MustCompile(`(^|[._])[0-9]{6,}($|[._])`)
)

// HardExcludedChromiumPref lists settings that must never be synced, by name (DESIGN sections 53.3 and 118).
func HardExcludedChromiumPref(name string) bool {
	l := strings.ToLower(name)
	if strings.HasSuffix(l, "_encrypted_hash") || len(name) > 300 || ChromiumActs(l) {
		return true
	}
	for _, pre := range hardChromiumPrefs {
		if ChromiumFirstList(l) && (pre == "autofill" || pre == "profile.content_settings") {
			continue // the on/off switches of the first list
		}
		if l == pre || strings.HasPrefix(l, pre+".") || (strings.HasSuffix(pre, "_") && strings.HasPrefix(l, pre)) {
			return true
		}
	}
	if strings.Contains(l, "search_provider") { // the search engines are MAC-protected, their copies too
		return true
	}
	// a key that is a web address or a host name (written with %2E for its dots) is a list of sites, not a setting
	if strings.Contains(l, "://") || strings.Contains(l, "%2e") || chromiumExtID.MatchString(l) || chromiumGUID.MatchString(l) ||
		longHex.MatchString(l) || longDigits.MatchString(l) {
		return true
	}
	if ChromiumFirstList(l) || chromiumFreed[name] {
		return false
	}
	for _, w := range nameWords(name) {
		if chromiumSecretWords[w] {
			return true
		}
	}
	return false
}

var (
	valPath   = regexp.MustCompile(`(?i)^(/|~/|[a-z]:[\\/]|\\\\|file:)`)
	valEmail  = regexp.MustCompile(`[^\s@/]+@[^\s@/]+\.[a-zA-Z]{2,}`)
	valURLkey = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://[^/]*@|^[a-z][a-z0-9+.-]*://[^?]*\?`)
	valBase64 = regexp.MustCompile(`^[A-Za-z0-9+/_-]{32,}={0,2}$`)
	valHex    = regexp.MustCompile(`(?i)^[0-9a-f]{24,}$`)
	valToken  = regexp.MustCompile(`^(v1[01]|v20|eyJ|ya29\.|sk-|ghp_)`)
	valNumber = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([eE]\+?[0-9]+)?$`)
)

// maxChromiumValue is the longest value (JSON text) that can be a choice; longer ones are stores and caches.
const maxChromiumValue = 16 << 10

// ChromiumValueBlocked looks at what a setting holds: a value that reads like a path, an identifier, a token, an
// address or a point in time is never sent, whatever the setting is called. txt is the JSON text of the value.
func ChromiumValueBlocked(txt string) bool {
	if len(txt) > maxChromiumValue {
		return true
	}
	dec := json.NewDecoder(strings.NewReader(txt))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return true
	}
	return blockedValue(v)
}

func blockedValue(v any) bool {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if blockedValue(e) {
				return true
			}
		}
	case map[string]any:
		for k, e := range x {
			if HardExcludedChromiumPref(strings.ReplaceAll(k, ".", "%2E")) || blockedValue(e) {
				return true
			}
		}
	case json.Number:
		return isTime(string(x))
	case string:
		if valNumber.MatchString(x) {
			return isTime(x) || len(x) >= 12
		}
		return valPath.MatchString(x) || valEmail.MatchString(x) || valURLkey.MatchString(x) || valHex.MatchString(x) ||
			valToken.MatchString(x) || chromiumGUID.MatchString(x) || chromiumExtID.MatchString(x) ||
			(valBase64.MatchString(x) && strings.ContainsAny(x, "0123456789") && strings.ToLower(x) != x)
	}
	return false
}

// isTime: a number in the range of a Unix time (seconds or milliseconds, 2014 to 2049) or of Chromium's own time
// (microseconds since 1601, the same years).
func isTime(s string) bool {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return false
	}
	return (f > 1.4e9 && f < 2.5e9) || (f > 1.4e12 && f < 2.5e12) || (f > 1.3e16 && f < 1.42e16)
}

//go:embed chromium_freed.txt
var chromiumFreedText string

var chromiumFreed = nameSet(chromiumFreedText)

//go:embed chromium_names.txt
var chromiumNamesText string

var chromiumNames = nameSet(chromiumNamesText)

// nameSet reads a list of names, one a line; "#" starts a comment line.
func nameSet(text string) map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Split(text, "\n") {
		if n = strings.TrimSpace(n); n != "" && !strings.HasPrefix(n, "#") {
			m[n] = true
		}
	}
	return m
}

// ChromiumShared says whether a setting means the same in every browser of the family: Chromium's source declares it
// (or a dictionary it lies in) and it is not a browser's own name.
func ChromiumShared(name string) bool {
	first, _, _ := strings.Cut(name, ".")
	switch first {
	case "brave", "vivaldi", "opera", "edge", "opr":
		return false
	}
	for n := name; ; {
		if chromiumNames[n] {
			return true
		}
		i := strings.LastIndexByte(n, '.')
		if i < 0 || !strings.Contains(n[:i], ".") { // a single word names too much to stand for what lies below it
			return ChromiumFirstList(name)
		}
		n = n[:i]
	}
}
