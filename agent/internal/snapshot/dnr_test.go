package snapshot

import (
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

// An add-on's blocking rules travel under the add-on's id and arrive under the UUID of the receiving profile.
// lit is a mozLz4 file that stores js uncompressed.
func lit(js string) string {
	b := binary.LittleEndian.AppendUint32([]byte("mozLz40\x00"), uint32(len(js)))
	n := len(js)
	if n < 15 {
		return string(append(append(b, byte(n<<4)), js...))
	}
	b = append(b, 0xf0)
	for n -= 15; n >= 255; n -= 255 {
		b = append(b, 255)
	}
	return string(append(append(b, byte(n)), js...))
}

var rulesA = lit(`{"schemaVersion":1,"staticRulesets":[],"dynamicRuleset":[{"id":1,"action":{"type":"block"},"condition":{"urlFilter":"A"}}]}`)

// Rules leave with their add-on; content Firefox would not read is not written; without the startup cache flag nothing is.
func TestBlockingRulesGuards(t *testing.T) {
	m := &Manifest{Files: map[string]FileEntry{}, Extensions: map[string]*ExtRecord{}}
	old := FileEntry{Size: 1, Chunks: []string{"x"}}
	(&Staged{}).CarryDeferred(m, &Manifest{Files: map[string]FileEntry{"extension-dnr/gone@b.json.lz4": old}}, "common")
	if len(m.Files) != 0 {
		t.Errorf("rules of a removed add-on stay: %v", m.Files)
	}
	if err := checkRules([]byte(rulesA)); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"", "junk", lit(`{"dynamicRuleset":[]}`), lit(`{"staticRulesets":{}}`), "mozLz40\x00\xff\xff\xff\x7f\x10a", rulesA[:len(rulesA)-3]} {
		if checkRules([]byte(bad)) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	// a block that copies from earlier output
	if got, ok := lz4Block([]byte{0x22, 'a', 'b', 2, 0, 0x10, 'z'}, 9); !ok || string(got) != "ababababz" {
		t.Errorf("lz4: %q %v", got, ok)
	}
}

func TestBlockingRulesSyncByAddonID(t *testing.T) {
	pol := policy.Embedded()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	const ua, ub = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa", "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"
	a := idbProfile(t, nil, nil)
	wr(t, a, "extension-dnr/"+ua+".json.lz4", rulesA, 0o600)
	blobs := map[string][]byte{}
	st, err := StageWith(a, t.TempDir(), pol, StageOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	m, refs, err := BuildLayer(st, "common", policy.Common, keys)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range refs {
		blobs[r.ID], _ = r.Read()
	}
	if _, ok := m.Files["extension-dnr/a@b.json.lz4"]; !ok {
		t.Fatalf("not staged: %v", m.Files)
	}
	// what was staged wins over the entry of an older version, which stays
	old := FileEntry{Size: 1, Chunks: []string{"x"}}
	st.CarryDeferred(m, &Manifest{Files: map[string]FileEntry{"extension-dnr/a@b.json.lz4": old, "extension-dnr/" + ua + ".json.lz4": old}}, policy.Common)
	if m.Files["extension-dnr/a@b.json.lz4"].Size == 1 || m.Files["extension-dnr/"+ua+".json.lz4"].Size != 1 {
		t.Errorf("carried: %v", m.Files)
	}
	delete(m.Files, "extension-dnr/"+ua+".json.lz4")

	b := idbProfile(t, nil, nil)
	wr(t, b, "prefs.js", `user_pref("extensions.webextensions.uuids", "{\"a@b\":\"`+ub+`\"}");`+"\n", 0o600)
	wr(t, b, "extension-dnr/"+ub+".json.lz4", "rules of B", 0o600)
	wr(t, b, "compatibility.ini", "[Compatibility]\nLastVersion=1\n", 0o600)
	backed := false
	_ = WalkBackup(b, pol, func(rel, _ string, _ fs.FileInfo, _ policy.Result) error {
		backed = backed || rel == "extension-dnr/"+ub+".json.lz4"
		return nil
	})
	if !backed {
		t.Error("B's rules are not backed up before they are replaced")
	}
	if _, err := Materialise(ApplyInput{ProfileDir: b, Pol: pol, Layers: map[string]*Manifest{policy.Common: m},
		Blob: func(id string) ([]byte, error) { return blobs[id], nil }}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(b, "extension-dnr", ub+".json.lz4")); string(got) != rulesA {
		t.Errorf("B holds %q", got)
	}
	if ini, _ := os.ReadFile(filepath.Join(b, "compatibility.ini")); string(ini) != "[Compatibility]\nLastVersion=1\nInvalidateCaches=1\n" {
		t.Errorf("startup cache not dropped: %q", ini)
	}
}
