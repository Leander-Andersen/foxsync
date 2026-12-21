package policy

import (
	"sort"
	"strings"
	"testing"
)

const bitwarden = "{446900e4-71c2-419f-a6a7-df9c091e268b}"

// policy/default.json carries the same list, for agents without the code exclusion.
func TestPasswordManagerRulesMatchTheList(t *testing.T) {
	var extdb, files []string
	for _, r := range Embedded().Rules {
		if id, ok := strings.CutPrefix(r.Match, "extidb:"); ok && !strings.HasPrefix(id, "uBlock0@") {
			id, ok = strings.CutSuffix(id, "/webExtensions-storage-local")
			if !ok || r.Target != Exclude {
				t.Errorf("unexpected rule %q", r.Match)
			}
			extdb = append(extdb, id)
		}
		if id, ok := strings.CutPrefix(r.Match, "file:browser-extension-data/"); ok && id != "**" {
			id, ok = strings.CutSuffix(id, "/**")
			if !ok || r.Target != Exclude {
				t.Errorf("unexpected rule %q", r.Match)
			}
			files = append(files, id)
		}
	}
	want := PasswordManagerIDs()
	sort.Strings(want)
	sort.Strings(extdb)
	sort.Strings(files)
	if strings.Join(extdb, " ") != strings.Join(want, " ") || strings.Join(files, " ") != strings.Join(want, " ") {
		t.Fatalf("rules and list differ:\n list  %v\n extidb %v\n file   %v", want, extdb, files)
	}
}

// What an agent without the code exclusion does with the policy: neither the database nor the old folder is taken,
// while another add-on's database still is.
func TestPasswordManagerRulesWorkWithoutTheCodeList(t *testing.T) {
	p := Embedded()
	ids := PasswordManagerIDs()
	defer SetPasswordManagersForTest(nil)()
	db := "idb/3647222921wleabcEoxlt-eengsairo.sqlite"
	for _, id := range ids {
		for _, v := range []string{id, strings.ToUpper(id)} {
			if p.ExtDBRule(v, db) == nil || p.ExtDBRule(v, db+"-wal") == nil {
				t.Errorf("%s: database not excluded", v)
			}
			if got := p.ClassifyFile("browser-extension-data/" + v + "/storage.js").Target; got != Exclude {
				t.Errorf("%s: old folder is %s", v, got)
			}
		}
	}
	if p.ExtDBRule("other@example.org", db) != nil || p.ClassifyFile("browser-extension-data/other@example.org/storage.js").Target != Common {
		t.Error("another add-on lost its storage")
	}
}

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
