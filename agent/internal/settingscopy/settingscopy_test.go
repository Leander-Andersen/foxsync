package settingscopy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/prefs"
)

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(dir, rel string) bool {
	_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	return err == nil
}

func prefsOf(t *testing.T, dir string) prefs.Map {
	t.Helper()
	m, _, err := prefs.Parse([]byte(read(t, dir, "prefs.js")))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

const srcPrefsJS = `// Mozilla User Preferences
user_pref("browser.uiCustomization.state", "{\"placements\":{\"nav-bar\":[\"back-button\"]}}");
user_pref("sidebar.verticalTabs", true);
user_pref("sidebar.revamp", true);
user_pref("browser.tabs.inTitlebar", 0);
user_pref("browser.tabs.warnOnClose", false);
user_pref("toolkit.legacyUserProfileCustomizations.stylesheets", true);
user_pref("extensions.activeThemeID", "firefox-compact-dark@mozilla.org");
user_pref("browser.startup.homepage", "https://example.org/");
user_pref("privacy.donottrackheader.enabled", true);
user_pref("browser.download.dir", "/home/me/Downloads");
user_pref("services.sync.username", "me@example.org");
user_pref("identity.fxaccounts.enabled", true);
user_pref("toolkit.telemetry.cachedClientID", "c0ffee");
user_pref("app.update.lastUpdateTime.x", 1700000000);
user_pref("extensions.webextensions.uuids", "{}");
user_pref("browser.search.region", "NO");
user_pref("sidebar.lastUsedTool", "bookmarks");
user_pref("foxsync.marker", "x");
`

// fixture builds a source profile full of secrets next to the things that are meant to be copied
func fixture(t *testing.T) (src, tgt, bk string) {
	root := t.TempDir()
	src, tgt, bk = filepath.Join(root, "src"), filepath.Join(root, "tgt"), filepath.Join(root, "backups")
	for _, d := range []string{src, tgt} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, src, "prefs.js", srcPrefsJS)
	write(t, src, "user.js", `user_pref("privacy.donottrackheader.enabled", false);`)
	write(t, src, "xulstore.json", `{"chrome://browser/content/browser.xhtml":{"main-window":{"width":"900"}}}`)
	write(t, src, "chrome/userChrome.css", "#nav-bar{order:1}")
	write(t, src, "chrome/sub/userContent.css", "body{}")
	write(t, src, "containers.json", `{"version":4,"identities":[{"userContextId":1,"name":"Work"}]}`)
	write(t, src, "search.json.mozlz4", "mozLz40\x00fake-search")
	write(t, src, "extensions/ublock@raymondhill.net.xpi", "PK-fake-xpi")
	write(t, src, "extensions.json", `{"addons":[{"id":"ublock@raymondhill.net","type":"extension","active":true,"location":"app-profile","defaultLocale":{"name":"uBlock"}},{"id":"builtin@mozilla.org","type":"extension","active":true,"location":"app-builtin"}]}`)
	// never copied
	for rel, c := range map[string]string{
		"places.sqlite": "BOOKMARKS", "places.sqlite-wal": "W", "favicons.sqlite": "F", "key4.db": "KEYS", "logins.json": "LOGINS",
		"cookies.sqlite": "COOKIES", "sessionstore-backups/recovery.jsonlz4": "SESSION", "sessionstore.jsonlz4": "S",
		"storage/default/https+++example.com/ls/data.sqlite": "LS", "formhistory.sqlite": "FH", "permissions.sqlite": "PERM",
		"cert9.db": "CERT", "cert_override.txt": "CO", "protections.sqlite": "P", "browser-extension-data/x/storage.js": "EXT",
		"signedInUser.json": "FXA", "foxsync-guard.json": "G", "times.json": "T",
	} {
		write(t, src, rel, c)
	}
	write(t, tgt, "prefs.js", `user_pref("browser.startup.homepage", "about:home");`+"\n"+`user_pref("my.own.pref", 7);`+"\n"+`user_pref("browser.tabs.warnOnClose", true);`+"\n")
	write(t, tgt, "containers.json", `{"version":4,"identities":[]}`)
	write(t, tgt, "places.sqlite", "TARGET-BOOKMARKS")
	return
}

func idle(string) (bool, string) { return false, "" }
func busy(string) (bool, string) { return true, "lock held by live pid 1" }
func fixedNow() time.Time        { return time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC) }
func allCats() []Category        { return AllCategories }

func opts(bk string, dry bool, cats ...Category) Options {
	if len(cats) == 0 {
		cats = DefaultCategories
	}
	return Options{Categories: cats, DryRun: dry, BackupDir: bk, InUse: idle, Now: fixedNow}
}

func TestCopyDefaultCategories(t *testing.T) {
	src, tgt, bk := fixture(t)
	res, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}}, opts(bk, false))
	if err != nil {
		t.Fatal(err)
	}
	// files
	if read(t, tgt, "xulstore.json") != read(t, src, "xulstore.json") {
		t.Error("xulstore.json not copied")
	}
	if read(t, tgt, "chrome/userChrome.css") != "#nav-bar{order:1}" || read(t, tgt, "chrome/sub/userContent.css") != "body{}" {
		t.Error("chrome folder not copied")
	}
	if !strings.Contains(read(t, tgt, "containers.json"), "Work") || !exists(tgt, "search.json.mozlz4") {
		t.Error("containers / search not copied")
	}
	if exists(tgt, "extensions/ublock@raymondhill.net.xpi") {
		t.Error("extensions are opt-in but were copied")
	}
	// prefs: merged, target-only prefs kept, user.js wins over prefs.js
	m := prefsOf(t, tgt)
	if m["my.own.pref"] != int64(7) {
		t.Errorf("target-only pref lost: %v", m["my.own.pref"])
	}
	if m["sidebar.verticalTabs"] != true || m["sidebar.revamp"] != true || m["browser.tabs.inTitlebar"] != int64(0) {
		t.Errorf("layout prefs missing: %v", m)
	}
	if m["browser.tabs.warnOnClose"] != false || m["browser.startup.homepage"] != "https://example.org/" {
		t.Errorf("general prefs not merged: %v", m)
	}
	if m["privacy.donottrackheader.enabled"] != false {
		t.Errorf("user.js must win over prefs.js: %v", m["privacy.donottrackheader.enabled"])
	}
	if m["extensions.activeThemeID"] != "firefox-compact-dark@mozilla.org" {
		t.Errorf("built-in theme id should be copied: %v", m["extensions.activeThemeID"])
	}
	if m["toolkit.legacyUserProfileCustomizations.stylesheets"] != true {
		t.Error("stylesheets pref missing")
	}
	// backup
	tr := res.Targets[0]
	if tr.Backup == "" || !strings.HasPrefix(tr.Backup, bk) {
		t.Fatalf("no backup folder: %q", tr.Backup)
	}
	if got := read(t, tr.Backup, "files/prefs.js"); !strings.Contains(got, "my.own.pref") || strings.Contains(got, "sidebar.revamp") {
		t.Errorf("backup does not hold the previous prefs.js: %s", got)
	}
	if !strings.Contains(read(t, tr.Backup, "files/containers.json"), `"identities":[]`) {
		t.Error("backup lacks the previous containers.json")
	}
	man := read(t, tr.Backup, "MANIFEST.txt")
	if !strings.Contains(man, "replaced  prefs.js") || !strings.Contains(man, "created   xulstore.json") {
		t.Errorf("manifest: %s", man)
	}
	if read(t, tgt, "places.sqlite") != "TARGET-BOOKMARKS" {
		t.Error("the target's own bookmarks were touched")
	}
}

func TestNeverCopiedAnything(t *testing.T) {
	src, tgt, bk := fixture(t)
	if _, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}}, opts(bk, false, allCats()...)); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"places.sqlite-wal", "favicons.sqlite", "key4.db", "logins.json", "cookies.sqlite", "sessionstore-backups", "sessionstore.jsonlz4",
		"storage", "formhistory.sqlite", "permissions.sqlite", "cert9.db", "cert_override.txt", "protections.sqlite", "browser-extension-data", "signedInUser.json", "foxsync-guard.json", "times.json"} {
		if exists(tgt, rel) {
			t.Errorf("%s was copied into the target", rel)
		}
	}
	if read(t, tgt, "places.sqlite") != "TARGET-BOOKMARKS" {
		t.Error("places.sqlite was replaced")
	}
	m := prefsOf(t, tgt)
	for _, k := range []string{"browser.download.dir", "services.sync.username", "identity.fxaccounts.enabled", "toolkit.telemetry.cachedClientID",
		"app.update.lastUpdateTime.x", "extensions.webextensions.uuids", "browser.search.region", "sidebar.lastUsedTool", "foxsync.marker"} {
		if _, ok := m[k]; ok {
			t.Errorf("pref %s was copied", k)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(tgt, "prefs.js")); strings.Contains(string(b), "c0ffee") || strings.Contains(string(b), "me@example.org") {
		t.Error("a secret value reached the target prefs.js")
	}
}

func TestClassifyExcluded(t *testing.T) {
	for _, n := range []string{"services.sync.username", "identity.fxaccounts.enabled", "toolkit.telemetry.cachedClientID", "datareporting.policy.firstRunURL",
		"browser.download.lastDir", "app.update.lastUpdateTime.x", "extensions.webextensions.uuids", "browser.newtabpage.activity-stream.impressionId",
		"foxsync.state", "signon.rememberSignons", "browser.search.region", "dom.push.userAgentID", "browser.startup.homepage_override.buildID",
		"devtools.some.lastUsed", "browser.contextual-services.contextId", "storage.vacuum.last.index", "places.history.enabled"} {
		if c, why := Classify(n, true); c != "" || why == "" {
			t.Errorf("%s classified as %q", n, c)
		}
	}
	if c, _ := Classify("browser.startup.homepage", "/home/me/page.html"); c != "" {
		t.Error("a pref holding a file path must be excluded")
	}
	for n, want := range map[string]Category{"browser.uiCustomization.state": Layout, "sidebar.verticalTabs": Layout, "browser.toolbars.bookmarks.visibility": Layout,
		"browser.tabs.inTitlebar": Layout, "toolkit.legacyUserProfileCustomizations.stylesheets": Theme, "browser.theme.toolbar-theme": Theme,
		"browser.startup.homepage": Prefs, "browser.tabs.warnOnClose": Prefs, "browser.search.suggest.enabled": Prefs} {
		if c, why := Classify(n, true); c != want {
			t.Errorf("%s: %q (%s), want %q", n, c, why, want)
		}
	}
	for _, rel := range []string{"places.sqlite", "key4.db", "logins.json", "storage/default/x", "chrome/cookies.sqlite", "sessionstore-backups/recovery.jsonlz4", "formhistory.sqlite", "cert9.db", "permissions.sqlite"} {
		if !NeverCopy(rel) {
			t.Errorf("%s should be on the never-copy list", rel)
		}
	}
	if NeverCopy("chrome/userChrome.css") || NeverCopy("xulstore.json") {
		t.Error("layout files wrongly on the never list")
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	src, tgt, bk := fixture(t)
	before := read(t, tgt, "prefs.js")
	res, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}}, opts(bk, true))
	if err != nil {
		t.Fatal(err)
	}
	if read(t, tgt, "prefs.js") != before || exists(tgt, "xulstore.json") || exists(tgt, "chrome") || exists(bk, ".") {
		t.Error("dry run wrote something")
	}
	names := map[string]string{}
	for _, c := range res.Targets[0].Changes {
		names[c.Kind+":"+c.Name] = c.Action
	}
	for _, want := range []string{"file:xulstore.json", "file:chrome/userChrome.css", "file:containers.json", "pref:sidebar.verticalTabs", "pref:browser.startup.homepage"} {
		if _, ok := names[want]; !ok {
			t.Errorf("dry run does not list %s: %v", want, names)
		}
	}
	if names["file:containers.json"] != "replace" || names["pref:browser.startup.homepage"] != "change" || names["pref:sidebar.revamp"] != "add" {
		t.Errorf("actions: %v", names)
	}
}

func TestOnlyRequestedCategories(t *testing.T) {
	src, tgt, bk := fixture(t)
	if _, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}}, opts(bk, false, Layout)); err != nil {
		t.Fatal(err)
	}
	m := prefsOf(t, tgt)
	if m["sidebar.revamp"] != true {
		t.Error("layout pref missing")
	}
	if m["browser.startup.homepage"] != "about:home" || exists(tgt, "chrome") || exists(tgt, "search.json.mozlz4") || read(t, tgt, "containers.json") != `{"version":4,"identities":[]}` {
		t.Error("something outside the layout category was copied")
	}
	if _, ok := m["toolkit.legacyUserProfileCustomizations.stylesheets"]; ok {
		t.Error("theme pref copied with layout only")
	}
}

func TestRefusedWhileRunning(t *testing.T) {
	src, tgt, bk := fixture(t)
	before := read(t, tgt, "prefs.js")
	var er *ErrRunning
	o := opts(bk, false)
	o.InUse = func(d string) (bool, string) { return d == tgt, "lock held" }
	if _, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}}, o); !errors.As(err, &er) || er.Path != tgt {
		t.Fatalf("target running: %v", err)
	}
	o.InUse = func(d string) (bool, string) { return d == src, "lock held" }
	if _, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}}, o); !errors.As(err, &er) || er.Path != src {
		t.Fatalf("source running: %v", err)
	}
	o.InUse = busy
	if _, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}}, o); err == nil {
		t.Fatal("dry run must refuse a running browser too")
	}
	if read(t, tgt, "prefs.js") != before || exists(tgt, "xulstore.json") || exists(bk, ".") {
		t.Error("something changed although the run was refused")
	}
}

func TestOneBusyTargetStopsAll(t *testing.T) {
	src, tgt, bk := fixture(t)
	tgt2 := filepath.Join(filepath.Dir(tgt), "tgt2")
	if err := os.Mkdir(tgt2, 0o700); err != nil {
		t.Fatal(err)
	}
	o := opts(bk, false)
	o.InUse = func(d string) (bool, string) { return d == tgt2, "x" }
	if _, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}, {Path: tgt2, Family: "firefox"}}, o); err == nil {
		t.Fatal("expected refusal")
	}
	if exists(tgt, "xulstore.json") {
		t.Error("the idle target was changed although another target was refused")
	}
}

func TestSameProfileAndIncompatible(t *testing.T) {
	src, tgt, bk := fixture(t)
	if _, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: src, Family: "firefox"}}, opts(bk, false)); err == nil {
		t.Error("copying a profile onto itself must be refused")
	}
	var ei *ErrIncompatible
	_, err := Run(Profile{Path: src, Family: "firefox", Version: "140.0"}, []Profile{{Path: tgt, Family: "firefox", Version: "128.0"}}, opts(bk, false))
	if !errors.As(err, &ei) {
		t.Errorf("a target with an older browser must be refused: %v", err)
	}
}

func TestCrossFamilySkipsSearch(t *testing.T) {
	src, tgt, bk := fixture(t)
	res, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "waterfox"}}, opts(bk, false))
	if err != nil {
		t.Fatal(err)
	}
	if exists(tgt, "search.json.mozlz4") || !exists(tgt, "xulstore.json") {
		t.Error("search must not cross browsers, layout must")
	}
	if !strings.Contains(strings.Join(res.Targets[0].Notes, "|"), "search engines were not copied") {
		t.Errorf("notes: %v", res.Targets[0].Notes)
	}
}

func TestThemeIDNeedsTheAddon(t *testing.T) {
	src, tgt, bk := fixture(t)
	write(t, src, "prefs.js", srcPrefsJS+`user_pref("extensions.activeThemeID", "mytheme@example.org");`+"\n")
	res, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}}, opts(bk, false))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := prefsOf(t, tgt)["extensions.activeThemeID"]; ok {
		t.Error("theme id copied although the target lacks the add-on")
	}
	if !strings.Contains(strings.Join(res.Targets[0].Notes, "|"), "mytheme@example.org") {
		t.Errorf("no note: %v", res.Targets[0].Notes)
	}
	write(t, tgt, "extensions.json", `{"addons":[{"id":"mytheme@example.org"}]}`)
	if _, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}}, opts(bk, false)); err != nil {
		t.Fatal(err)
	}
	if prefsOf(t, tgt)["extensions.activeThemeID"] != "mytheme@example.org" {
		t.Error("theme id should be copied when the target has the add-on")
	}
}

func TestExtensionsOptIn(t *testing.T) {
	src, tgt, bk := fixture(t)
	res, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}}, opts(bk, false, Extensions))
	if err != nil {
		t.Fatal(err)
	}
	if read(t, tgt, "extensions/ublock@raymondhill.net.xpi") != "PK-fake-xpi" {
		t.Error("xpi not copied")
	}
	if len(res.Extensions) != 1 || res.Extensions[0].ID != "ublock@raymondhill.net" || res.Extensions[0].Name != "uBlock" {
		t.Errorf("extension report: %+v", res.Extensions)
	}
	if exists(tgt, "browser-extension-data") {
		t.Error("extension data must never be copied")
	}
}

func TestNewTargetDryRunAndRun(t *testing.T) {
	src, _, bk := fixture(t)
	res, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: "/nonexistent/new", Family: "firefox", New: true}}, opts(bk, true))
	if err != nil || len(res.Targets[0].Changes) == 0 {
		t.Fatalf("dry run for a new profile: %v %+v", err, res)
	}
	fresh := filepath.Join(t.TempDir(), "fresh")
	if err := os.Mkdir(fresh, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: fresh, Family: "firefox"}}, opts(bk, false)); err != nil {
		t.Fatal(err)
	}
	if prefsOf(t, fresh)["sidebar.verticalTabs"] != true || !exists(fresh, "chrome/userChrome.css") {
		t.Error("fresh profile not filled")
	}
}

func TestParseCategories(t *testing.T) {
	c, err := ParseCategories("")
	if err != nil || len(c) != 5 {
		t.Errorf("default: %v %v", c, err)
	}
	for _, x := range c {
		if x == Extensions {
			t.Error("extensions must not be a default")
		}
	}
	if _, err := ParseCategories("layout,bookmarks"); err == nil {
		t.Error("unknown category accepted")
	}
}

// Copying settings with the add-ons takes a password manager's XPI and none of its data (DESIGN section 61).
func TestPasswordManagerDataIsNotCopied(t *testing.T) {
	src, tgt, bk := fixture(t)
	const id = "keepassxc-browser@keepassxc.org"
	write(t, src, "extensions/"+id+".xpi", "PK-fake-xpi")
	write(t, src, "extensions.json", `{"addons":[{"id":"`+id+`","type":"extension","active":true,"location":"app-profile"}]}`)
	secrets := []string{
		"storage/default/moz-extension+++aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa/idb/a.sqlite",
		"browser-extension-data/" + id + "/storage.js", "storage-sync-v2.sqlite",
	}
	for _, rel := range secrets {
		write(t, src, rel, "SECRET")
	}
	write(t, tgt, "browser-extension-data/"+id+"/storage.js", "MINE")
	if _, err := Run(Profile{Path: src, Family: "firefox"}, []Profile{{Path: tgt, Family: "firefox"}}, opts(bk, false, allCats()...)); err != nil {
		t.Fatal(err)
	}
	if !exists(tgt, "extensions/"+id+".xpi") {
		t.Error("the add-on was not copied")
	}
	if exists(tgt, "storage") || exists(tgt, "storage-sync-v2.sqlite") || read(t, tgt, "browser-extension-data/"+id+"/storage.js") != "MINE" {
		t.Error("add-on data was copied")
	}
}
