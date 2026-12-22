package policy

import "strings"

// Add-ons a person signs in to (DESIGN section 61): password managers above all, and with them authenticators, crypto
// wallets, sign-in helpers and VPNs. The add-on itself syncs; its data never does: it holds sign-in tokens, a
// per-installation id, keys or an encrypted vault, so one computer's copy must not replace another's. Like HardExcluded
// this is code, not policy: a server policy cannot switch it off. The names below say "password manager" for all of them.

// passwordManagerIDs are the Firefox-family add-on ids, each checked against addons.mozilla.org. Leave out add-ons whose
// data people want on every computer (script managers, content blockers, containers).
var passwordManagerIDs = []string{
	// password managers
	"{446900e4-71c2-419f-a6a7-df9c091e268b}",       // Bitwarden
	"{d634138d-c276-4fc8-924b-40a0ea21d284}",       // 1Password
	"support@lastpass.com",                         // LastPass
	"78272b6fa58f4a1abaac99321d503a20@proton.me",   // Proton Pass
	"password-manager-firefox-extension@apple.com", // iCloud Passwords
	"keepassxc-browser@keepassxc.org",              // KeePassXC-Browser
	"keefox@chris.tomlinson",                       // Kee
	"{69ef9498-0139-43e4-97b8-942982ac9158}",       // KeePassHelper
	"keepasshttp-connector@addons.brandt.tech",     // KeePassHttp-Connector
	"jetpack-extension@dashlane.com",               // Dashlane
	"nordpassStandalone@nordsecurity.com",          // NordPass
	"idsafe@norton.com",                            // Norton Password Manager
	"rf-firefox@siber.com",                         // RoboForm
	"KeeperFFStoreExtension@KeeperSecurityInc",     // Keeper
	"passbolt@passbolt.com",                        // Passbolt
	"passwordmanager@avira.com",                    // Avira Password Manager
	"passwordmanager@avast.com",                    // Avast Password Manager
	"password-manager@f-secure.com",                // F-Secure Password Manager
	"firefox-enpass@enpass.io",                     // Enpass
	"{ecb80162-dfbd-4d91-a8da-17b35ba4707a}",       // Sticky Password
	"info@safe-in-cloud.com",                       // SafeInCloud
	"jid1-jAUWJuglb1SqUQ@jetpack",                  // Zoho Vault
	"ncpasswords@mdns.eu",                          // Passwords for Nextcloud
	"firefox@heylogin.com",                         // heylogin
	// authenticators and sign-in helpers
	"authenticator@mymindstorm", // Authenticator
	"admin@2fas.com",            // 2FAS Auth
	"plugin@okta.com",           // Okta Browser Plugin
	"private-relay@firefox.com", // Firefox Relay
	"addon@simplelogin",         // SimpleLogin
	// crypto wallets
	"webextension@metamask.io",               // MetaMask
	"{7c42eea1-b3e4-4be4-a56f-82a5852b12dc}", // Phantom
	"{6d72262a-b243-4dc6-8f4f-be96c74e0a86}", // Solflare
	"ronin-wallet@axieinfinity.com",          // Ronin Wallet
	"keplr-extension@keplr.app",              // Keplr
	"wallet@tonkeeper.com",                   // Tonkeeper
	// VPNs with an account
	"nordvpnproxy@nordvpn.com",               // NordVPN
	"vpn@proton.ch",                          // Proton VPN
	"vpn@mozilla.com",                        // Mozilla VPN
	"{732216ec-0dab-43bb-ac85-4b5e1977599d}", // Surfshark
	"browser@tunnelbear.com",                 // TunnelBear
	"{7dd882da-eb07-4d46-8343-3a181cdc4c3f}", // Norton VPN
	"enquiry@purevpn.com",                    // PureVPN
	"secureline-vpn@avast.com",               // Avast SecureLine VPN
}

// setUpPerComputer are those of the list above that have no account to sign in to: authenticators and crypto wallets.
var setUpPerComputer = []string{
	"authenticator@mymindstorm", "admin@2fas.com",
	"webextension@metamask.io", "{7c42eea1-b3e4-4be4-a56f-82a5852b12dc}", "{6d72262a-b243-4dc6-8f4f-be96c74e0a86}",
	"ronin-wallet@axieinfinity.com", "keplr-extension@keplr.app", "wallet@tonkeeper.com",
}

// IsSetUpPerComputer says whether id is an authenticator or a wallet of the list.
func IsSetUpPerComputer(id string) bool {
	for _, p := range setUpPerComputer {
		if strings.EqualFold(p, id) {
			return true
		}
	}
	return false
}

// PasswordManagerIDs returns a copy of the list.
func PasswordManagerIDs() []string { return append([]string(nil), passwordManagerIDs...) }

// IsPasswordManager says whether id is one of the password manager add-ons (letter case is ignored).
func IsPasswordManager(id string) bool {
	for _, p := range passwordManagerIDs {
		if strings.EqualFold(p, id) {
			return true
		}
	}
	return false
}

// PasswordManagerPath says whether a profile-relative slash path lies in a password manager's legacy storage folder
// (browser-extension-data/<id>/). The other storage folder is named by a per-profile UUID, which a path alone does not
// reveal: snapshot.Walk handles it.
func PasswordManagerPath(rel string) bool {
	parts := strings.Split(rel, "/")
	return len(parts) >= 2 && strings.EqualFold(parts[0], "browser-extension-data") && IsPasswordManager(parts[1])
}

// SetPasswordManagersForTest replaces the list, so that tests can act as an agent from before it existed (nil). Tests
// only: nothing in the program calls it.
func SetPasswordManagersForTest(ids []string) (restore func()) {
	old := passwordManagerIDs
	passwordManagerIDs = ids
	return func() { passwordManagerIDs = old }
}
