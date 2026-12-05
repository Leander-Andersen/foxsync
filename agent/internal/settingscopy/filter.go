package settingscopy

import (
	"regexp"
	"strings"
)

// Classification of preferences. A pref is first checked against the NEVER list (ids, tokens, accounts,
// timestamps, telemetry, paths: never copied, whatever category is selected), then against the layout and theme
// allow lists, then against the deny prefixes of the general "prefs" category. Everything else that remains is a
// general setting.

// neverSubstrings: a pref whose lower-cased name contains one of these is never copied.
var neverSubstrings = []string{
	"lastused", "lastupdate", "lasttime", ".last", "_last", "timestamp", "uuid", "guid", "clientid", "useragentid",
	"impressionid", "token", "secret", "password", "email", "account", "buildid", "storeid", "profilegroup",
	"foxsync", "telemetry", "cachedclient", "services.sync", ".sync.", "fxaccounts", "installdate", "firstrun",
}

// neverPrefixes: whole families of prefs that identify a person, an account or this installation, or that
// belong to this computer (hardware, folders) rather than to the profile's look and behaviour.
var neverPrefixes = []string{
	"services.", "identity.", "toolkit.telemetry.", "datareporting.", "app.", "signon.", "storage.", "places.",
	"browser.places.", "browser.bookmarks.", "browser.migration.", "browser.sessionstore.", "dom.push.",
	"browser.contextual-services.", "browser.discovery.", "browser.pagethumbnails.", "gecko.", "print.",
	"media.gmp", "media.hardware", "gfx.", "extensions.", "browser.engagement.", "browser.topsites.",
	"browser.newtabpage.pinned", "browser.newtabpage.blocked", "browser.newtabpage.storage",
	"browser.startup.homepage_override.", "browser.download.dir", "browser.download.lastdir",
	"browser.download.folderlist", "browser.cache.disk.parent_directory", "browser.search.", "security.sandbox.",
	"privacy.sanitize.pending", "network.trr.uri", "foxsync.",
}

// allowedDespitePrefix: exact names (lower case) that are allowed although a deny prefix matches.
var allowedDespitePrefix = map[string]bool{
	"browser.search.suggest.enabled": true,
}

var idSuffix = regexp.MustCompile(`[._-](id|ids)$`)
var absPath = regexp.MustCompile(`^(/|[A-Za-z]:[\\/]|file:)`)

// layoutPrefixes are the layout-only prefs (toolbars, sidebar, vertical tabs, look of the tab strip).
var layoutPrefixes = []string{
	"browser.uicustomization.", "sidebar.", "browser.toolbars.", "browser.tabs.intitlebar", "browser.tabs.tabminwidth",
	"browser.tabs.tabclipwidth", "browser.tabs.closebuttons", "browser.tabs.hoverpreview.", "browser.tabs.insertaftercurrent",
	"browser.tabs.tabmanager.", "browser.uidensity", "browser.compactmode.", "browser.tabs.drawintitlebar",
}

var themePrefixes = []string{"browser.theme.", "toolkit.legacyuserprofilecustomizations.", "waterfox.ui."}

// ThemeIDPref is the pref naming the active theme add-on; it is only copied when the target has that add-on.
const ThemeIDPref = "extensions.activeThemeID"

// Classify returns the category a pref belongs to, or "" with the reason it is excluded.
func Classify(name string, val any) (Category, string) {
	l := strings.ToLower(name)
	if s, ok := val.(string); ok && absPath.MatchString(s) {
		return "", "its value is a file path of this computer"
	}
	if name == ThemeIDPref {
		return Theme, ""
	}
	if allowedDespitePrefix[l] {
		return Prefs, ""
	}
	for _, s := range neverSubstrings {
		if strings.Contains(l, s) {
			return "", "identifies the user, an account or this installation (" + strings.Trim(s, "._") + ")"
		}
	}
	if idSuffix.MatchString(l) {
		return "", "is an id"
	}
	for _, p := range layoutPrefixes {
		if strings.HasPrefix(l, p) {
			return Layout, ""
		}
	}
	for _, p := range themePrefixes {
		if strings.HasPrefix(l, p) {
			return Theme, ""
		}
	}
	for _, p := range neverPrefixes {
		if strings.HasPrefix(l, p) {
			return "", "belongs to " + p + "* (accounts, telemetry, install state or per-computer data)"
		}
	}
	return Prefs, ""
}

// neverFilePrefixes: profile files and folders that are never copied by this feature, in any category. Every file
// operation is checked against this list as a second line of defence behind the fixed list of files each
// category copies.
var neverFilePrefixes = []string{
	"places.sqlite", "favicons.sqlite", "key4.db", "key3.db", "logins", "cookies.sqlite", "sessionstore", "storage",
	"formhistory", "permissions", "cert9.db", "cert8.db", "cert_override", "webappsstore", "content-prefs",
	"protections.sqlite", "pkcs11.txt", "signedinuser", "foxsync", "bookmarkbackups", "browser-extension-data",
	"datareporting", "saved-telemetry-pings", "autofill", "credentialstore", "handlers.json", "weave",
}

// NeverCopy reports whether a profile-relative slash path is on the never-copy list.
func NeverCopy(rel string) bool {
	for _, part := range strings.Split(strings.ToLower(rel), "/") {
		for _, p := range neverFilePrefixes {
			if strings.HasPrefix(part, p) {
				return true
			}
		}
	}
	return false
}
