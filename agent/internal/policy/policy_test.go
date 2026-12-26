package policy

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// The credential / session files from DESIGN section 1 must never be synced.
var neverSync = []string{
	"logins.json", "logins-backup.json", "key4.db", "key4.db-wal", "key3.db", "cert9.db", "cert8.db",
	"cookies.sqlite", "cookies.sqlite-wal", "sessionstore.jsonlz4", "sessionstore-backups/recovery.jsonlz4",
	"sessionstore-backups/previous.jsonlz4", "formhistory.sqlite", "autofill-profiles.json", "signedInUser.json",
	"storage/default/https+++example.com/ls/data.sqlite", "storage/default/https+++example.com/idb/x.sqlite",
	"storage/permanent/chrome/idb/x.sqlite", "storage/ls-archive.sqlite", "storage/default/moz-extension+++uuid", // dir chain only
	"lock", ".parentlock", "places.sqlite-wal", "places.sqlite-shm", "pkcs11.txt",
}

func TestCredentialsAlwaysExcluded(t *testing.T) {
	embedded := Embedded()
	// A hostile policy that tries to sync everything as common: the hard list must still win.
	permissive, err := Parse([]byte(`{"version":1,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"file:**","target":"common"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range neverSync {
		for name, p := range map[string]*Policy{"embedded": embedded, "permissive": permissive} {
			if got := p.ClassifyFile(f).Target; got != Exclude {
				t.Errorf("%s policy: %q classified %q, want exclude", name, f, got)
			}
		}
	}
	for _, name := range []string{"identity.fxaccounts.foo", "services.sync.username"} {
		if permissive.ClassifyPref(name) != Exclude || embedded.ClassifyPref(name) != Exclude {
			t.Errorf("pref %s not excluded", name)
		}
	}
}

func TestClassification(t *testing.T) {
	p := Embedded()
	cases := map[string]Result{
		"prefs.js":              {Common, "prefs"},
		"user.js":               {Common, ""},
		"chrome/userChrome.css": {Common, ""},
		"chrome/sub/dir/x.css":  {Common, ""},
		"places.sqlite":         {Native, "places"},
		"xulstore.json":         {Native, ""},
		"extensions/{uuid}.xpi": {Common, "extensions"},
		"extensions.json":       {Common, "extensions"},
		"storage/default/moz-extension+++abc-def/idb/x": {Common, "extension-storage"},
		"some-unknown-file.bin":                         {Exclude, ""},
		"nested/unknown/file":                           {Exclude, ""},
		"favicons.sqlite":                               {Exclude, ""},
		"compatibility.ini":                             {Exclude, ""},
		"containers.json":                               {Common, "keyed-json"},
		"some/dir/thing.tmp":                            {Exclude, ""},
		"datareporting/archived/x.json":                 {Exclude, ""},
	}
	for f, want := range cases {
		if got := p.ClassifyFile(f); got != want {
			t.Errorf("%q: got %+v want %+v", f, got, want)
		}
	}
	prefCases := map[string]string{
		"waterfox.theme":                 Native,
		"browser.startup.homepage":       Common,
		"app.update.auto":                Exclude,
		"toolkit.telemetry.enabled":      Exclude,
		"gfx.webrender.all":              Exclude,
		"print.printer_x.y":              Exclude,
		"media.gmp-widevinecdm.abi":      Exclude,
		"extensions.webextensions.uuids": Exclude,
	}
	for n, want := range prefCases {
		if got := p.ClassifyPref(n); got != want {
			t.Errorf("pref %q: got %q want %q", n, got, want)
		}
	}
	if p.ClassifyExt("uBlock0@raymondhill.net").Target != Common {
		t.Error("ext default")
	}
}

func TestFirstMatchWins(t *testing.T) {
	p, err := Parse([]byte(`{"version":1,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[
	 {"match":"file:a/b.txt","target":"native"},{"match":"file:a/**","target":"exclude"},{"match":"file:*.txt","target":"common"},{"match":"file:**/*.log","target":"exclude"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]string{"a/b.txt": Native, "a/c.txt": Exclude, "z.txt": Common, "dir/z.txt": Exclude, "x.log": Exclude, "d/e/x.log": Exclude} {
		if got := p.ClassifyFile(f).Target; got != want {
			t.Errorf("%q: got %q want %q", f, got, want)
		}
	}
}

func TestPruneDir(t *testing.T) {
	p := Embedded()
	for _, d := range []string{"cache2", "crashes", "datareporting", "sessionstore-backups", "storage/default/https+++x.com", "gmp-gmpopenh264"} {
		if !p.PruneDir(d) {
			t.Errorf("%s should be pruned", d)
		}
	}
	for _, d := range []string{"chrome", "extensions", "storage", "storage/default", "storage/default/moz-extension+++abc", "browser-extension-data", "foo"} {
		if p.PruneDir(d) {
			t.Errorf("%s must not be pruned", d)
		}
	}
}

func TestEmbeddedMatchesRepoPolicy(t *testing.T) {
	src, err := os.ReadFile("../../../policy/default.json")
	if err != nil {
		t.Skip("repo policy not available")
	}
	if !bytes.Equal(src, EmbeddedBytes()) {
		t.Fatal("internal/policy/default.json is stale: run `go generate ./internal/policy` (or make policy)")
	}
}

func TestRejectsBadPolicy(t *testing.T) {
	for _, s := range []string{`{}`, `{"version":1,"rules":[{"match":"nope","target":"common"}]}`, `{"version":1,"rules":[{"match":"file:x","target":"weird"}]}`} {
		if _, err := Parse([]byte(s)); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}

func TestLoginsDBAlwaysExcluded(t *testing.T) {
	// a hostile/permissive server policy that puts everything in common
	p, err := Parse([]byte(`{"version":1,"rules":[{"match":"file:**","target":"common"},{"match":"pref:*","target":"common"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"logins.db", "logins.db-wal", "logins.db-shm", "logins.db-journal", "logins.json", "c4a2e807.sqlite", "c4a2e807.sqlite-wal"} {
		if r := p.ClassifyFile(f); r.Target != Exclude {
			t.Errorf("%s classified %q under a permissive policy", f, r.Target)
		}
	}
	for _, n := range []string{"toolkit.profiles.storeID", "toolkit.profiles.x"} {
		if p.ClassifyPref(n) != Exclude {
			t.Errorf("%s not excluded", n)
		}
	}
	// and under the real default policy the telemetry/experiment files are excluded
	d := Embedded()
	for _, f := range []string{"ExperimentStoreData.json", "domain_to_categories.sqlite", "events/x", "bounce-tracking-protection.sqlite", "AlternateServices.bin", "storage.sqlite", "settings/x/y", "Profile Groups/a.sqlite"} {
		if r := d.ClassifyFile(f); r.Target != Exclude {
			t.Errorf("default policy: %s -> %q", f, r.Target)
		}
	}
	if d.ClassifyFile("waterfox-blocker/list.json").Target != Native || d.ClassifyPref("browser.migration.waterfox_version") != Native {
		t.Error("waterfox-only items must be native")
	}
}

func TestAutoUpdateFlag(t *testing.T) {
	if !Embedded().AutoUpdateEnabled() {
		t.Fatal("default policy must allow auto update")
	}
	var nilp *Policy
	if !nilp.AutoUpdateEnabled() {
		t.Fatal("nil policy defaults to true")
	}
	raw := `{"version":1,"retention":{"keep_all_days":1,"keep_daily_days":1},"auto_update":false,"rules":[{"match":"file:x","target":"common"}]}`
	p, err := Parse([]byte(raw))
	if err != nil || p.AutoUpdateEnabled() {
		t.Fatalf("auto_update false must disable: %v", err)
	}
	p, _ = Parse([]byte(strings.Replace(raw, `"auto_update":false,`, "", 1)))
	if !p.AutoUpdateEnabled() {
		t.Fatal("absent means enabled")
	}
}

// PF-10: noise prefs/files Firefox writes on its own are excluded, in any letter case; real settings
// and extension storage are untouched.
func TestNoiseExclusionsCaseInsensitive(t *testing.T) {
	p := Embedded()
	for _, n := range []string{
		"browser.safebrowsing.provider.google4.lastupdatetime", "browser.safebrowsing.provider.mozilla.nextupdatetime",
		"browser.safebrowsing.provider.google5.nextupdatetime.goog-downloadwhite-proto",
		"browser.safebrowsing.provider.google.lastUpdateTime", "services.settings.last_update_seconds",
		"services.settings.last_etag", "services.settings.clock_skew_seconds", "places.database.lastMaintenance",
		"privacy.purge_trackers.last_purge", "browser.sessionstore.upgradeBackup.latestBuildID",
		"services.settings.main.cfr.last_check", "services.settings.blocklists.gfx.last_check", "extensions.getAddons.cache.lastUpdate",
		"browser.region.update.updated", "privacy.sanitize.pending", "extensions.dnr.lastStoreUpdateTag.11111111-1111-4111-8111-111111111111", "browser.contextual-services.contextId.timestamp-in-seconds",
		"captchadetection.lastSubmission", "browser.startup.couldRestoreSession.count",
		"privacy.purge_trackers.date_in_cookie_database", "browser.crashReports.cleanupCheck.lastDate",
	} {
		if got := p.ClassifyPref(n); got != Exclude {
			t.Errorf("pref %q: got %q, want exclude", n, got)
		}
	}
	for _, n := range []string{"browser.safebrowsing.malware.enabled", "services.settings.server", "browser.startup.page", "privacy.trackingprotection.enabled"} {
		if got := p.ClassifyPref(n); got != Common {
			t.Errorf("pref %q must still sync (common), got %q", n, got)
		}
	}
	for _, f := range []string{"Telemetry.ShutdownTime.txt", "telemetry.shutdowntime.txt"} {
		if got := p.ClassifyFile(f).Target; got != Exclude {
			t.Errorf("file %q: got %q, want exclude", f, got)
		}
	}
	// extension storage (including .metadata-v2) and chrome/ stay synced
	for _, f := range []string{
		"storage/default/moz-extension+++abc-def/.metadata-v2", "storage/default/moz-extension+++abc-def/idb/x.sqlite", "chrome/userChrome.css",
	} {
		if got := p.ClassifyFile(f).Target; got != Common {
			t.Errorf("file %q must stay common, got %q", f, got)
		}
	}
	if !p.PruneDir("Events") {
		t.Error("PruneDir must follow the case-insensitive exclude rule")
	}
	if p.PruneDir("Chrome") {
		t.Error("Chrome/ holds common files (case-insensitive rule); it must not be pruned")
	}
}
