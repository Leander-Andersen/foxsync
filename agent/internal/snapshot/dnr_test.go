package snapshot

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

// An add-on's blocking rules travel under the add-on's id and arrive under the UUID of the receiving profile.
func TestBlockingRulesSyncByAddonID(t *testing.T) {
	pol := policy.Embedded()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	const ua, ub = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa", "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"
	a := idbProfile(t, "rec", nil, nil)
	wr(t, a, "extension-dnr/"+ua+".json.lz4", "rules of A", 0o600)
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

	b := idbProfile(t, "rec", nil, nil)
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
	if got, _ := os.ReadFile(filepath.Join(b, "extension-dnr", ub+".json.lz4")); string(got) != "rules of A" {
		t.Errorf("B holds %q", got)
	}
	if ini, _ := os.ReadFile(filepath.Join(b, "compatibility.ini")); string(ini) != "[Compatibility]\nLastVersion=1\nInvalidateCaches=1\n" {
		t.Errorf("startup cache not dropped: %q", ini)
	}
}
