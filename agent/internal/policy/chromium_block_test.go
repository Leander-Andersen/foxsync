package policy

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// What a name must not look like when it travels. Deliberately looser and written apart from the block list itself, so
// that a new name of a new browser version is noticed.
var suspicious = regexp.MustCompile(`(?i)passw|passphrase|passkey|token|secret|salt|hash|cookie|auth|credential|account|gaia|signin|sign_in|sync|e?mail|wallet|vpn|payment|autofill|encrypt|crypt|guid|uuid|(^|[._])ids?($|[._])|_id|path|director|folder|timestamp|_time|time_|date|last_|window_placement|metric|stats|key`)

// Names that look like one of these and are a plain choice. Each was looked at.
var looked = map[string]bool{
	"profile.password_manager_leak_detection":                                  true,
	"browser.clear_data_on_exit.cookies":                                       true,
	"browser.spawn_ntp_on_last_tab":                                            true,
	"credentials_enable_passwordgeneration":                                    true,
	"credentials_enable_passwordreveal":                                        true,
	"edge.bookmarks.suggest_folder":                                            true,
	"profile.default_content_setting_values.has_migrated_local_network_access": false, // state, blocked
	"browser.clear_data.cookies":                                               true,  // tick box: clear cookies too
	"browser.clear_data.cookies_basic":                                         true,
	"browser.clear_data.time_period":                                           true, // the range chosen in the dialog
	"browser.clear_data.time_period_basic":                                     true,
	"browser.clear_data.form_data":                                             true,
	"browser.clear_data.passwords":                                             true,
	"profile.default_content_setting_values.cookies":                           true, // allow or block
	"profile.cookie_controls_mode":                                             true,
	"profile.block_third_party_cookies":                                        true,
	"profile.password_manager_enabled":                                         true, // on or off
	"credentials_enable_service":                                               true,
	"credentials_enable_autosignin":                                            true,
	"autofill.profile_enabled":                                                 true,
	"autofill.credit_card_enabled":                                             true,
	"import_dialog_autofill_form_data":                                         true, // a switch: import form entries too
	"omnibox.keyword_space_triggering_enabled":                                 true, // a switch: space starts a search keyword
	"url_keyed_anonymized_data_collection.enabled":                             true, // a switch: send browsing statistics or not
	"webkit.webprefs.encrypted_media_enabled":                                  true, // a switch: protected video
	"Keybindings.Settings.AdvancedEnabled":                                     true, // a switch: keyboard shortcuts
	"guided_switch.enabled":                                                    true, // a switch: Edge feature
	"startpage.crypto_briefing_enabled":                                        true, // a switch: start page panel
	"ui.time_converter.enabled":                                                true, // a switch: selection pop-up
}

func TestChromiumNamesOfRealProfiles(t *testing.T) {
	files, err := filepath.Glob("testdata/chromium-names/*.txt")
	if err != nil || len(files) < 7 {
		t.Fatalf("fixtures: %v %d", err, len(files))
	}
	p := Embedded()
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		travel := 0
		for _, n := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			target := p.ClassifyChromiumPref(n)
			if target == Exclude {
				continue
			}
			travel++
			if suspicious.MatchString(n) && !looked[n] {
				t.Errorf("%s: %q travels (%s) and looks like a secret, id, path or time: block it, or add it to `looked`", filepath.Base(f), n, target)
			}
			if ChromiumShared(n) != (target == Common) {
				t.Errorf("%s: %q is in the %s layer", filepath.Base(f), n, target)
			}
		}
		if travel == 0 {
			t.Errorf("%s: nothing travels", f)
		}
	}
}

func TestChromiumBlockedValues(t *testing.T) {
	blocked := []string{
		`"/home/alice/Downloads"`, `"C:\\Users\\Alice"`, `"file:///tmp/x"`, `"alice@example.org"`, `"13442949536837695"`,
		`13442949536837695`, `1.3442949753706172e+16`, `1798475937.123511`, `1798475937123`, `"07039c41-ec27-42f3-adaa-5f1badff39a0"`,
		`"3bb7d4ac83a94e128327"` + ``, `"GZcsuJU9NPkLNwFLxnKu+HC2eP5p+YFUcx6xyQ10cYVJ2Oe3"`, `"v10abcdef"`, `"eyJhbGciOi.x"`,
		`"https://alice:pw@example.org/"`, `"https://example.org/?token=1"`, `["ok","/etc/passwd"]`, `[{"auth_token":"x"}]`,
		`"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`, `"` + strings.Repeat("a b ", 5000) + `"`,
	}
	blocked[10] = `"0123456789abcdef01234567"`
	for _, v := range blocked {
		if !ChromiumValueBlocked(v) {
			t.Errorf("value %.60s travels", v)
		}
	}
	for _, v := range []string{`true`, `3`, `-16777216`, `"en-US,en"`, `["en-US","nb"]`, `"https://example.org/start"`, `1.2`, `"Times New Roman"`, `[]`, `"16"`} {
		if ChromiumValueBlocked(v) {
			t.Errorf("value %s is blocked", v)
		}
	}
}
