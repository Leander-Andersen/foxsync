package policy

import (
	"strings"
	"testing"
)

const bitwarden = "{446900e4-71c2-419f-a6a7-df9c091e268b}"

// A server policy cannot switch the exclusion off.
func TestPasswordManagerPathsAreHardExcluded(t *testing.T) {
	p, err := Parse([]byte(`{"version":99,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"file:**","target":"common"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range PasswordManagerIDs() {
		for _, rel := range []string{"browser-extension-data/" + id + "/storage.js", "browser-extension-data/" + strings.ToUpper(id) + "/sub/x"} {
			if p.ClassifyFile(rel).Target != Exclude {
				t.Errorf("%s not excluded", rel)
			}
		}
	}
	if !IsPasswordManager(strings.ToUpper(bitwarden)) || IsPasswordManager("other@example.org") {
		t.Error("id matching")
	}
	if p.ClassifyFile("browser-extension-data/other@example.org/storage.js").Target != Common {
		t.Error("another add-on excluded")
	}
}

// The data of ordinary add-ons must keep syncing: a wrong id in the list would silently stop it.
func TestOrdinaryAddonsAreNotInTheSignInList(t *testing.T) {
	for _, id := range []string{
		"uBlock0@raymondhill.net", "firefox@tampermonkey.net", "{aecec67f-0d10-4fa7-b7c7-609a2db280cf}", // Violentmonkey
		"{e4a8a97b-f2ed-450b-b12d-ee082ba24781}", // Greasemonkey
		"@testpilot-containers", "vimium-c@gdh1995.cn", "leechblockng@proginosko.com", "griffpatch@griffpatch.co.uk", "",
	} {
		if IsPasswordManager(id) {
			t.Errorf("%q must keep syncing its data", id)
		}
	}
	seen := map[string]bool{}
	for _, id := range PasswordManagerIDs() {
		k := strings.ToLower(id)
		if id == "" || strings.TrimSpace(id) != id || seen[k] {
			t.Errorf("empty, padded or repeated id %q", id)
		}
		seen[k] = true
	}
}
