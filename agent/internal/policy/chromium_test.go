package policy

import "testing"

// Files that must never be synced from a Chromium-family profile, whatever the policy says.
var chromiumNeverSync = []string{
	"Login Data", "Login Data-journal", "Login Data For Account", "Login Data For Account-journal",
	"Cookies", "Cookies-journal", "Extension Cookies", "Web Data", "Web Data-journal", "Account Web Data",
	"Network/Cookies", "Network/Network Persistent State", "Network/TransportSecurity", "Network/Reporting and NEL",
	"Sessions/Session_13441205176", "Sessions/Tabs_13441205176", "Session Storage/000003.log", "Sessions_Encrypted",
	"Current Session", "Current Tabs", "Last Session", "Last Tabs",
	"Local Storage/leveldb/000003.log", "Local Storage/leveldb/CURRENT", "IndexedDB/https_example.org_0.indexeddb.leveldb/LOG",
	"Service Worker/Database/000003.log", "Service Worker/CacheStorage/x/index",
	"Cache/Cache_Data/index", "Code Cache/js/index", "GPUCache/data_0", "DawnGraphiteCache/data_0", "DawnWebGPUCache/index",
	"Secure Preferences", "Secure Preferences.bak", "Local State", "Sync Data/LevelDB/000003.ldb", "Sync Data/LevelDB/LOCK",
	"Local Extension Settings/abcdefghijklmnopabcdefghijklmnop/000003.log", "Sync Extension Settings/x/LOG",
	"SingletonLock", "SingletonCookie", "SingletonSocket", "LOCK", "LOG", "History-journal", "History-wal", "x/y.lock", "Foo.tmp",
	"File System/000/t/Paths/000.log", "databases/Databases.db", "blob_storage/abc/1", "shared_proto_db/000003.log",
	"AccountBookmarks", "Bookmarks.bak", "BookmarkMergedSurfaceOrdering",
	"trusted_vault.pb", "MediaDeviceSalts", "MediaDeviceSalts-journal", "Shared Dictionary/db", "SharedStorage", "Accounts/Default/x", "DIPS", "DIPS-wal",
	"Interest Groups", "Conversions", "Favicons", "Top Sites", "Shortcuts", "Visited Links", "a/b/Login Data", "Extensions/abc/1.0/Cookies",
	"Extensions/abc/1.0/manifest.json", "Unknown File", "some/dir/Preferences", "Bookmarks/x", "History/x",
}

func TestChromiumNeverSyncedEvenIfPolicyTriesToInclude(t *testing.T) {
	embedded := Embedded()
	permissive, err := Parse([]byte(`{"version":1,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"file:**","target":"common"}],
		"chromium_rules":[{"match":"file:**","target":"common"},{"match":"pref:*","target":"common"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range chromiumNeverSync {
		for name, p := range map[string]*Policy{"embedded": embedded, "permissive": permissive} {
			if got := p.ClassifyChromiumFile(f).Target; got != Exclude {
				t.Errorf("%s policy: %q classified %q, want exclude", name, f, got)
			}
		}
	}
	// settings that carry a MAC, an account, or a key
	for _, n := range []string{
		"protection.macs.homepage", "protection.super_mac", "homepage", "homepage_is_newtabpage", "session.startup_urls", "session.restore_on_startup",
		"default_search_provider_data.template_url_data", "search_provider_overrides", "browser.show_home_button",
		"extensions.settings.abcdefghijklmnopabcdefghijklmnop.state", "extensions.ui.developer_mode", "google.services.account_id",
		"signin.allowed", "sync.has_setup_completed", "os_crypt.portal.prev_desktop", "pinned_tabs", "prefs.preference_reset_time",
		"media.storage_id_salt", "homepage_encrypted_hash", "account_values.homepage", "profile.info_cache.Default.name",
		"brave.wallet.keyrings", "brave.rewards.enabled", "brave.sync_v2.enabled",
		"account_info", "account_info.0.email", "sharing.vapid_key", "media_router.receiver_id_hash_token", "push_messaging.app_ids",
		"profile.gaia_cookie.changed_time", "profile.gaia_info_picture_url", "brave.stats.weekly", "brave.p3a.enabled", "brave.referral.promo_code",
		"brave.brave_vpn.x", "optimization_guide.hintsfetcher", "segmentation_platform.client_result_prefs", "privacy_sandbox.m1.topics_enabled", "trusted_vault.x",
		"intl.accept_languages", "download.default_directory", "profile.content_settings.exceptions.cookies", "totally.unknown.setting", "browser.window_placement.x",
	} {
		for name, p := range map[string]*Policy{"embedded": embedded, "permissive": permissive} {
			if got := p.ClassifyChromiumPref(n); got != Exclude {
				t.Errorf("%s policy: setting %q classified %q, want exclude", name, n, got)
			}
		}
	}
}

func TestChromiumClassification(t *testing.T) {
	p := Embedded()
	files := map[string]Result{
		"Bookmarks":               {Common, "chromebookmarks"},
		"Preferences":             {Common, "chromeprefs"},
		"History":                 {Native, "chromehistory"},
		"Custom Dictionary.txt":   {Common, ""},
		"Extensions/abc/1.0/x.js": {Exclude, ""},
		"Favicons":                {Exclude, ""},
		"Top Sites":               {Exclude, ""},
		"some-unknown-file":       {Exclude, ""},
	}
	for f, want := range files {
		if got := p.ClassifyChromiumFile(f); got != want {
			t.Errorf("file %q: got %+v want %+v", f, got, want)
		}
	}
	prefs := map[string]string{
		"bookmark_bar.show_on_all_tabs":                 Common,
		"browser.theme.color_scheme2":                   Common,
		"webkit.webprefs.default_font_size":             Common,
		"profile.default_content_setting_values.popups": Common,
		"safebrowsing.enabled":                          Common,
		"profile.content_settings.exceptions.cookies":   Exclude,
		"download.default_directory":                    Exclude,
		"intl.accept_languages":                         Exclude,
		"hardware_acceleration_mode.enabled":            Exclude,
		"something.new.in.a.later.version":              Exclude,
	}
	for n, want := range prefs {
		if got := p.ClassifyChromiumPref(n); got != want {
			t.Errorf("setting %q: got %q want %q", n, got, want)
		}
	}
	// the Firefox rules are untouched by the new list
	if p.ClassifyFile("Bookmarks").Target != Exclude || p.ClassifyPref("bookmark_bar.show_on_all_tabs") != Common {
		t.Error("the Firefox classification changed")
	}
}

func TestChromiumPruneDir(t *testing.T) {
	p := Embedded()
	for _, d := range []string{"Cache", "Code Cache", "GPUCache", "Local Storage", "IndexedDB", "Service Worker", "Network", "Sessions", "Sync Data", "Extensions", "Download Service", "shared_proto_db"} {
		if !p.PruneChromiumDir(d) {
			t.Errorf("directory %q should be pruned", d)
		}
	}
}

func TestChromiumRulesFallBackToBuiltInWhenAbsent(t *testing.T) {
	old, err := Parse([]byte(`{"version":9,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"file:**","target":"native"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := old.ClassifyChromiumFile("Bookmarks"); got.Handler != "chromebookmarks" {
		t.Fatalf("a policy without chromium_rules classified Bookmarks as %+v", got)
	}
}

func TestChromiumRulesRejectBad(t *testing.T) {
	for _, body := range []string{
		`{"version":1,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"file:**","target":"native"}],"chromium_rules":[{"match":"ext:x","target":"common"}]}`,
		`{"version":1,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"file:**","target":"native"}],"chromium_rules":[{"match":"file:x","target":"bogus"}]}`,
	} {
		if _, err := Parse([]byte(body)); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}
