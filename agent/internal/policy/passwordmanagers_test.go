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
