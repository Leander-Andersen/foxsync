package policy

import "testing"

func TestIDBNameHash(t *testing.T) {
	// real file seen in a profile: 3647222921wleabcEoxlt-eengsairo.sqlite is webExtensions-storage-local
	if h := IDBNameHash("webExtensions-storage-local"); h != "3647222921" {
		t.Errorf("hash = %s", h)
	}
	if h := IDBNameHash("uBlock0CacheStorage"); h != "1671402671" {
		t.Errorf("hash = %s", h)
	}
}

func TestExtDBRule(t *testing.T) {
	p := Embedded()
	const ubo = "uBlock0@raymondhill.net"
	cache := "1671402671ulBlocok0CacheStorage" // hash + whatever scrambled name
	for rel, want := range map[string]bool{
		"idb/" + cache + ".sqlite":                   true,
		"idb/" + cache + ".sqlite-wal":               true,
		"idb/" + cache + ".sqlite-shm":               true,
		"idb/" + cache + ".files/1":                  true,
		"idb/" + cache + ".files/sub/2":              true,
		"IDB/" + cache + ".SQLITE":                   true,
		"idb/3647222921wleabcEoxlt-eengsairo.sqlite": false, // storage.local: settings and user filters
		"idb/" + cache:                               false, // neither a database nor a .files dir
		"idb/" + cache + ".files":                    false,
		"idb/16714026710xyz.sqlite":                  false, // a longer hash that merely starts with ours
		"idb/1671402671.sqlite":                      false, // no name part
		".metadata-v2":                               false,
		"storage.js":                                 false,
		"x/idb/" + cache + ".sqlite":                 false,
	} {
		if got := p.ExtDBRule(ubo, rel) != nil; got != want {
			t.Errorf("ExtDBRule(%s, %q) = %v, want %v", ubo, rel, got, want)
		}
	}
	if r := p.ExtDBRule(ubo, "idb/"+cache+".sqlite"); r == nil || r.DBName() != "uBlock0CacheStorage" {
		t.Errorf("rule: %+v", r)
	}
	if p.ExtDBRule("other@example.org", "idb/"+cache+".sqlite") != nil {
		t.Error("another extension's database with the same name excluded")
	}
	if p.ExtDBRule("UBLOCK0@RAYMONDHILL.NET", "idb/"+cache+".sqlite") == nil {
		t.Error("extension ids match case-insensitively like every rule")
	}
	var nilPol *Policy
	if nilPol.ExtDBRule(ubo, "idb/"+cache+".sqlite") != nil || nilPol.HasExtDBRules() {
		t.Error("nil policy")
	}
	if !p.HasExtDBRules() {
		t.Error("embedded policy has no extidb rule")
	}
}

func TestExtDBRuleParse(t *testing.T) {
	mk := func(match, target string) error {
		_, err := Parse([]byte(`{"version":1,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"` + match + `","target":"` + target + `"}]}`))
		return err
	}
	if err := mk("extidb:a@b/DbName", "exclude"); err != nil {
		t.Errorf("valid rule rejected: %v", err)
	}
	for _, c := range [][2]string{
		{"extidb:a@b/DbName", "common"}, // can only exclude
		{"extidb:a@b", "exclude"},       // no database
		{"extidb:a@b/", "exclude"},
		{"extidb:/Db", "exclude"},
		{"extidb:a@b/Db*", "exclude"}, // names are literal
		{"extidb:a@b/1Db", "exclude"}, // a digit start is ambiguous with the hash
	} {
		if mk(c[0], c[1]) == nil {
			t.Errorf("%v accepted", c)
		}
	}
	// an extidb rule never classifies files, prefs or extensions
	p, _ := Parse([]byte(`{"version":1,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"extidb:*/Db","target":"exclude"}]}`))
	if p.ClassifyExt("a@b").Target != Common || p.ClassifyFile("x").Target != Exclude {
		t.Error("extidb rule leaked into other kinds")
	}
}
