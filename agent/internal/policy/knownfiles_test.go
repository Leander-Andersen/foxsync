package policy

import "testing"

// What real Firefox profiles hold (fresh and used): every file is named, so doctor stays silent about them, and only
// what a person made or set syncs.
func TestBrowserFilesAreNamed(t *testing.T) {
	p := Embedded()
	synced := []string{"prefs.js", "user.js", "chrome/userChrome.css", "handlers.json", "containers.json", "search.json.mozlz4",
		"xulstore.json", "permissions.sqlite", "content-prefs.sqlite", "places.sqlite", "extensions.json", "extension-settings.json",
		"extension-preferences.json", "extension-store/data.safe.bin", "extension-store-menus/data.safe.bin", "storage-sync-v2.sqlite",
		"persdict.dat", "customKeys.json", "wallpaper/8f1c.jpg", "browser-extension-data/a@example.org/storage.js"}
	for _, f := range synced {
		if !p.Named(f) || p.ClassifyFile(f).Target == Exclude {
			t.Errorf("%s: does not sync", f)
		}
	}
	for _, f := range []string{"addons.json", "AlternateServices.bin", "times.json", "crashes/store.json.mozlz4", "datareporting/state.json",
		"domain_to_categories.sqlite", "protections.sqlite", "security_state/crlite.filter", "settings/data.safe.bin",
		"startupCache/urlCache.bin", "storage/permanent/chrome/.metadata-v2", "shield-preference-experiments.json",
		"remote-settings/quicksuggest-amp.sql", "extensions/staged/newtab@mozilla.org.xpi", "cert_override.txt", "logins.db", "ExperimentStoreData.json", "ExperimentDataStore.json", "autofill.db", "lockstore.keys.sqlite",
		"synced-tabs.db-shm", "credentialstate.sqlite-wal", "networkGeolocationCache.json", "a27ddf1e.sqlite", "activity-stream.shortcut_cache.json", "MarionetteActivePort"} {
		if !p.Named(f) || p.ClassifyFile(f).Target != Exclude {
			t.Errorf("%s: want named and not synced", f)
		}
	}
	if p.Named("something-new.json") || p.ClassifyFile("something-new.json").Target != Exclude {
		t.Error("a new browser file must be unnamed and not synced")
	}
	for _, n := range []string{"browser.migration.version", "network.cookie.CHIPS.lastMigrateDatabase", "pdfjs.migrationVersion",
		"nimbus.migrations.latest", "nimbus.profileId", "browser.newtabpage.activity-stream.impressionId",
		"browser.cache.disk.parent_directory", "browser.open.lastDir"} {
		if p.ClassifyPref(n) != Exclude {
			t.Errorf("pref %s syncs", n)
		}
	}
	if p.ClassifyPref("network.proxy.type") != Common {
		t.Error("proxy settings are not decided here")
	}
}
