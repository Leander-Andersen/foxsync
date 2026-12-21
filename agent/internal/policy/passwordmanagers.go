package policy

import "strings"

// Password manager add-ons (DESIGN section 61). The add-on itself syncs; its data never does: it holds sign-in tokens,
// a per-installation id and an encrypted vault, so one computer's copy must not replace another's. Like HardExcluded this
// is code, not policy: a server policy cannot switch it off. policy/default.json carries matching rules only so that
// agents without this code stop syncing the main database (a test keeps the two in step).

// passwordManagerIDs are the Firefox-family add-on ids, each checked against addons.mozilla.org.
var passwordManagerIDs = []string{
	"{446900e4-71c2-419f-a6a7-df9c091e268b}",     // Bitwarden
	"{d634138d-c276-4fc8-924b-40a0ea21d284}",     // 1Password
	"support@lastpass.com",                       // LastPass
	"78272b6fa58f4a1abaac99321d503a20@proton.me", // Proton Pass
	"keepassxc-browser@keepassxc.org",            // KeePassXC-Browser
	"jetpack-extension@dashlane.com",             // Dashlane
	"nordpassStandalone@nordsecurity.com",        // NordPass
	"rf-firefox@siber.com",                       // RoboForm
	"KeeperFFStoreExtension@KeeperSecurityInc",   // Keeper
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
