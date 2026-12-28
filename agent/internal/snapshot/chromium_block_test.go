package snapshot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/policy"
)

// Made-up secrets in every section that must never leave: none may be in what is staged, whatever the policy says.
func TestChromiumSecretsNeverStaged(t *testing.T) {
	const s = "SECRET-SENTINEL"
	sections := []string{
		"protection.macs.homepage", "protection.super_mac", "homepage", "session.startup_urls", "default_search_provider_data.template_url_data",
		"extensions.settings.aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.data", "extensions.ui.developer_mode", "pinned_tabs",
		"account_values.homepage", "account_info", "google.services.last_username", "signin.scoped", "sync.cachekey", "gaia_cookie.hash",
		"os_crypt.encrypted_key", "profile.gaia_name", "gcm.push", "invalidation.client", "oauth2.refresh", "sharing.vapid", "push_messaging.app",
		"enterprise_profile_guid", "enterprise_signin.policy_recovery_token", "password_manager.hash_list", "profile.password_hash_data_list",
		"payments.cards", "autofill.profiles", "profile.content_settings.exceptions.cookies", "partition.per_host_zoom_levels",
		"media.device_id_salt", "media_router.receiver_id_hash_token", "privacy_sandbox.topics", "trusted_vault.keys", "web_apps.installed",
		"custom_handlers.registered_protocol_handlers", "download.default_directory", "savefile.default_directory", "selectfile.last_directory",
		"printing.print_preview_sticky_settings", "proxy.server", "devtools.preferences.snippets", "browser.window_placement.left",
		"intl.app_locale", "profile.name", "brave.sync_v2.seed", "brave.wallet.keyrings", "brave.rewards.wallet", "brave.brave_vpn.credential",
		"brave.ai_chat.premium_credential", "vivaldi.sync.token", "vivaldi.account.username", "vivaldi.mail.accounts", "opera.account.token",
		"edge.account.name", "edge_wallet.card", "foxsync.store.items",
		// names no list knows
		"something.api_token", "something.clientSecret", "something.device_uuid", "something.userEmail", "something.wallet_seed",
	}
	doc := map[string]any{}
	put := func(name string, v any) {
		parts := strings.Split(name, ".")
		cur := doc
		for _, p := range parts[:len(parts)-1] {
			next, ok := cur[p].(map[string]any)
			if !ok {
				next = map[string]any{}
				cur[p] = next
			}
			cur = next
		}
		cur[parts[len(parts)-1]] = v
	}
	for i, n := range sections {
		put(n, s+"-"+string(rune('a'+i%26)))
	}
	// secrets under harmless names: only the value gives them away
	for name, v := range map[string]string{
		"something.note": "/home/alice/" + s, "something.other": "alice@" + s + ".example.org",
		"something.third": "eyJ" + s, "something.fourth": "https://example.org/?t=" + s,
	} {
		put(name, v)
	}
	put("something.harmless", "kept")
	dir := t.TempDir()
	b, _ := json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(dir, "Preferences"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	pol, err := policy.Parse([]byte(`{"version":9,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"file:**","target":"common"}],
		"chromium_rules":[{"match":"file:Preferences","target":"common","handler":"chromeprefs"},{"match":"pref:*.*","target":"common"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]*policy.Policy{"built in": policy.Embedded(), "everything allowed": pol} {
		st, err := StageChromium(dir, t.TempDir(), p, StageOpts{})
		if err != nil {
			t.Fatal(err)
		}
		out, _ := json.Marshal(st.Prefs)
		if strings.Contains(string(out), s) {
			t.Errorf("%s policy: a made-up secret is staged: %s", name, out)
		}
		if !strings.Contains(string(out), "something.harmless") {
			t.Errorf("%s policy: the harmless setting is not staged: %s", name, out)
		}
		st.Cleanup()
	}
}

// What one computer cannot speak about is not a removal, and a version saved by the short list removes none of the rest.
func TestChromiumHeldAndOlderVersions(t *testing.T) {
	dir := t.TempDir()
	prefsFile := filepath.Join(dir, "Preferences")
	write := func(txt string) {
		if err := os.WriteFile(prefsFile, []byte(txt), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"something":{"where":"/home/alice/x","choice":1},"safebrowsing":{"enabled":true},"protection":{"macs":{"other":{"tracked":"00"}}}}`)
	pol := policy.Embedded()
	st, err := StageChromium(dir, t.TempDir(), pol, StageOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	man := &Manifest{Prefs: map[string]any{}}
	base := &Manifest{Prefs: map[string]any{"something.where": `"mine"`, "other.tracked": `2`, "something.gone": `3`}}
	st.CarryChromiumPrefs(man, base, policy.Native)
	if man.Prefs["something.where"] != `"mine"` || man.Prefs["other.tracked"] != `2` || man.Prefs["something.gone"] != nil {
		t.Fatalf("carried: %v", man.Prefs)
	}
	layer := func(v int, p map[string]any) *Manifest {
		return &Manifest{V: v, Fam: FamChromium, Files: map[string]FileEntry{}, Prefs: p}
	}
	apply := func(v int) string {
		in := ApplyInput{ProfileDir: dir, Pol: pol, Layers: map[string]*Manifest{
			policy.Common: layer(v, map[string]any{}),
			policy.Native: layer(v, map[string]any{"something.where": `"theirs"`}),
		}}
		if err := writeChromePrefs(in, &ApplyResult{}); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(prefsFile)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := apply(ManifestVersionChrome); !strings.Contains(got, `"choice":1`) || strings.Contains(got, `"enabled":true`) || !strings.Contains(got, "/home/alice/x") {
		t.Fatalf("older version: %s", got)
	}
	if got := apply(ManifestVersionChromeAll); strings.Contains(got, `"choice"`) || !strings.Contains(got, "/home/alice/x") {
		t.Fatalf("current version: %s", got)
	}
}
