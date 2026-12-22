package snapshot

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

const (
	pwmID      = "KeeperFFStoreExtension@KeeperSecurityInc"
	pwmIDLower = "keeperffstoreextension@keepersecurityinc" // ids match whatever their letter case
	pwmUUID    = "aaaaaaaa-2222-4222-8222-aaaaaaaaaaaa"
	plainID    = "plain@example.org"
	plainUUID  = "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"
	lostUUID   = "cccccccc-2222-4222-8222-cccccccccccc" // prefs.js does not name it
)

func pwmProfile(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "p.default")
	wr(t, dir, "prefs.js", `user_pref("extensions.webextensions.uuids", "{\"`+pwmIDLower+`\":\"`+pwmUUID+`\",\"`+plainID+`\":\"`+plainUUID+`\"}");
`, 0o600)
	var addons []string
	for _, id := range []string{pwmIDLower, plainID} {
		addons = append(addons, `{"id":"`+id+`","location":"app-profile","version":"1.0","active":true}`)
		wr(t, dir, "extensions/"+id+".xpi", "XPI", 0o644)
	}
	wr(t, dir, "extensions.json", `{"schemaVersion":37,"addons":[`+strings.Join(addons, ",")+`]}`, 0o644)
	for _, u := range []string{pwmUUID, pwmUUID + "^userContextId=4294967295", plainUUID, lostUUID} {
		mark := "SECRET "
		if u == plainUUID {
			mark = "PLAIN "
		}
		if u == lostUUID {
			mark = "UNKNOWN "
		}
		for _, f := range []string{"idb/3647222921wleabcEoxlt-eengsairo.sqlite", "idb/9x.files/1", "ls/data.sqlite", "cache/morgue/1", ".metadata-v2"} {
			wr(t, dir, "storage/default/moz-extension+++"+u+"/"+f, mark+f, 0o644)
		}
	}
	wr(t, dir, "browser-extension-data/"+pwmIDLower+"/storage.js", "SECRET old", 0o644)
	wr(t, dir, "browser-extension-data/"+plainID+"/storage.js", "PLAIN old", 0o644)
	return dir
}

// noRules is a policy that syncs every file: the exclusion does not depend on the policy.
func noRules(t *testing.T) *policy.Policy {
	t.Helper()
	p, err := policy.Parse([]byte(`{"version":99,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"file:prefs.js","target":"common","handler":"prefs"},{"match":"file:extensions.json","target":"common","handler":"extensions"},{"match":"file:**","target":"common"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func stageCommon(t *testing.T, dir string, pol *policy.Policy) (*Manifest, []ChunkRef) {
	t.Helper()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	st, err := StageWith(dir, t.TempDir(), pol, StageOpts{Platform: map[string]string{"firefox": "153.7.0"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Cleanup)
	m, refs, err := BuildLayer(st, "common", policy.Common, keys)
	if err != nil {
		t.Fatal(err)
	}
	return m, refs
}

func TestPasswordManagerDataIsNeverStaged(t *testing.T) {
	dir := pwmProfile(t)
	m, refs := stageCommon(t, dir, noRules(t))
	r := m.Extensions[pwmIDLower]
	if r == nil || r.XPI == nil || len(r.Entry) == 0 {
		t.Fatalf("the add-on itself must sync: %+v", r)
	}
	if len(r.Storage) != 0 {
		t.Errorf("password manager storage in the manifest: %v", r.Storage)
	}
	if len(m.Extensions[plainID].Storage) != 5 {
		t.Errorf("another add-on's storage: %v", m.Extensions[plainID].Storage)
	}
	if _, ok := m.Files["browser-extension-data/"+pwmIDLower+"/storage.js"]; ok {
		t.Error("old storage folder in the manifest")
	}
	if _, ok := m.Files["browser-extension-data/"+plainID+"/storage.js"]; !ok {
		t.Error("another add-on's old storage folder is gone")
	}
	for _, ref := range refs {
		pt, _ := ref.Read()
		if strings.HasPrefix(string(pt), "SECRET") || strings.HasPrefix(string(pt), "UNKNOWN") {
			t.Fatalf("staged: %q", pt)
		}
	}
	// the walk (stage, backup, removal of unlisted files) does not enter the folders at all
	if err := Walk(dir, noRules(t), func(rel, _ string, _ os.FileInfo, _ policy.Result) error {
		if strings.Contains(rel, pwmUUID) || strings.Contains(rel, pwmIDLower+"/") {
			t.Errorf("walked %s", rel)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ex := ExcludedExtStorage(dir, policy.Embedded())
	if len(ex) != 1 || !ex[0].PasswordManager || ex[0].ID != pwmIDLower || ex[0].Files != 10 || len(ex[0].Databases) != 0 {
		t.Errorf("inspect: %+v", ex)
	}
}

// A manifest written by an older agent is read without the data, and applying it neither writes nor deletes any.
func TestOldManifestNeverTouchesPasswordManagerData(t *testing.T) {
	src := pwmProfile(t)
	restore := policy.SetPasswordManagersForTest(nil)
	m, refs := stageCommon(t, src, noRules(t))
	m.Conflicts = []ConflictEntry{
		{Kind: "extension-file", Key: pwmIDLower + "/|ls/data.sqlite", Kept: "local"},
		{Kind: "file", Key: "browser-extension-data/" + pwmIDLower + "/storage.js", Kept: "local"},
		{Kind: "extension-file", Key: pwmIDLower + ".xpi", Kept: "local"},
		{Kind: "extension-file", Key: plainID + "/|ls/data.sqlite", Kept: "local"},
	}
	m.Decided = []ConflictEntry{{Kind: "extension-file", Key: pwmIDLower + "/|ls/data.sqlite", Kept: "local", Resolved: 1}}
	raw, err := m.Marshal()
	restore()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Extensions[pwmIDLower].Storage) == 0 {
		t.Fatal("setup: the old manifest has no password manager storage")
	}
	read, err := ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Extensions[pwmIDLower].Storage) != 0 || len(read.Decided) != 0 {
		t.Errorf("not dropped: %v %v", read.Extensions[pwmIDLower].Storage, read.Decided)
	}
	var left []string
	for _, c := range read.Conflicts {
		left = append(left, c.Key)
	}
	if strings.Join(left, " ") != pwmIDLower+".xpi "+plainID+"/|ls/data.sqlite" {
		t.Errorf("conflicts left: %v", left)
	}
	for _, b := range read.Blobs() {
		for _, ref := range refs {
			if pt, _ := ref.Read(); ref.ID == b && strings.HasPrefix(string(pt), "SECRET") {
				t.Errorf("still referenced: %q", pt)
			}
		}
	}

	store := map[string][]byte{}
	for _, ref := range refs {
		store[ref.ID], _ = ref.Read()
	}
	apply := func(target string, man *Manifest) {
		t.Helper()
		if _, err := Materialise(ApplyInput{ProfileDir: target, Pol: noRules(t), Layers: map[string]*Manifest{policy.Common: man},
			Blob: func(id string) ([]byte, error) { return store[id], nil }}); err != nil {
			t.Fatal(err)
		}
	}
	mine := pwmProfile(t)
	own := []string{"storage/default/moz-extension+++" + pwmUUID + "/ls/data.sqlite", "storage/default/moz-extension+++" + pwmUUID + "^userContextId=4294967295/.metadata-v2", "browser-extension-data/" + pwmIDLower + "/storage.js"}
	for _, p := range own {
		wr(t, mine, p, "MINE", 0o644)
	}
	check := func(step string) {
		t.Helper()
		for _, p := range own {
			if b, _ := os.ReadFile(filepath.Join(mine, p)); string(b) != "MINE" {
				t.Errorf("%s: %s = %q", step, p, b)
			}
		}
	}
	apply(mine, read)
	check("apply")
	// the add-on was removed on the other computer: it goes, its data stays
	without := *read
	without.Extensions = map[string]*ExtRecord{plainID: read.Extensions[plainID]}
	apply(mine, &without)
	check("add-on removed")
	if _, err := os.Stat(filepath.Join(mine, "extensions", pwmIDLower+".xpi")); err == nil {
		t.Error("the removed add-on is still there")
	}
}

// Storage whose owner prefs.js does not name is never uploaded, whoever it belongs to.
func TestUnknownStorageUUIDIsNotSynced(t *testing.T) {
	dir := pwmProfile(t)
	wr(t, dir, "prefs.js", "// nothing yet\n", 0o600)
	m, refs := stageCommon(t, dir, noRules(t))
	for id, r := range m.Extensions {
		if len(r.Storage) != 0 {
			t.Errorf("%s: storage without a known owner: %v", id, r.Storage)
		}
	}
	for _, ref := range refs {
		if pt, _ := ref.Read(); strings.Contains(string(pt), "idb/") {
			t.Fatalf("staged: %q", pt)
		}
	}
}

// Chromium-family profiles sync no add-on storage at all.
func TestChromiumNeverSyncsExtensionStorage(t *testing.T) {
	dir := t.TempDir()
	const ext = "abcdefghijklmnopabcdefghijklmnop"
	files := []string{
		"Local Extension Settings/" + ext + "/000003.log", "Sync Extension Settings/" + ext + "/000003.log",
		"Managed Extension Settings/" + ext + "/000003.log", "IndexedDB/chrome-extension_" + ext + "_0.indexeddb.leveldb/000003.log",
		"Local Storage/leveldb/000003.log", "Extension State/000003.log", "Sync App Settings/" + ext + "/000003.log",
	}
	for _, f := range files {
		wr(t, dir, f, "SECRET", 0o600)
	}
	wr(t, dir, "Preferences", "{}", 0o600)
	pol := policy.Embedded()
	if err := WalkChromium(dir, pol, func(rel, _ string, _ os.FileInfo, _ policy.Result) error {
		if rel != "Preferences" {
			t.Errorf("walked %s", rel)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := MaterialiseChromium(ApplyInput{ProfileDir: dir, Pol: pol, Layers: map[string]*Manifest{policy.Common: {}, policy.Native: {}}}); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != "SECRET" {
			t.Errorf("%s: %q", f, b)
		}
	}
}

// A phase-2 snapshot lists extension storage as plain files: none of them is written into a password manager's folder,
// whatever their letter case (on Windows it is the same folder).
func TestPlainStoragePathsNeverReachPasswordManagerData(t *testing.T) {
	id := strings.Repeat("a", 64)
	e := FileEntry{Mode: 0o644, MTime: 1, Size: 6, Chunks: []string{id}}
	paths := []string{
		"storage/default/moz-extension+++" + pwmUUID + "/ls/data.sqlite",
		"Storage/Default/Moz-Extension+++" + strings.ToUpper(pwmUUID) + "/ls/data.sqlite",
	}
	for _, p := range paths {
		dir := pwmProfile(t) // a fresh one: applying a layer rewrites prefs.js
		if _, err := Materialise(ApplyInput{ProfileDir: dir, Pol: noRules(t), Layers: map[string]*Manifest{policy.Common: {Files: map[string]FileEntry{p: e}}},
			Blob: func(string) ([]byte, error) { return []byte("THEIRS"), nil }}); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, p)); err == nil && string(b) == "THEIRS" {
			t.Errorf("%s was written", p)
		}
	}
}

func TestSignInNotices(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "p.default")
	const auth = "authenticator@mymindstorm"
	var addons []string
	for id, name := range map[string]string{pwmID: "Keeper", auth: "Authenticator", plainID: "Plain"} {
		addons = append(addons, `{"id":"`+id+`","location":"app-profile","defaultLocale":{"name":"`+name+`"}}`)
		wr(t, dir, "extensions/"+id+".xpi", "XPI", 0o644)
	}
	wr(t, dir, "extensions.json", `{"addons":[`+strings.Join(addons, ",")+`]}`, 0o644)
	got := SignInNotices(dir)
	sort.Strings(got)
	want := []string{"Authenticator: set up here, foxsync does not copy its codes or keys", "Keeper: sign in on this computer"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q", got)
	}
	wr(t, dir, "browser-extension-data/"+pwmID+"/storage.js", "x", 0o644)
	wr(t, dir, "prefs.js", `user_pref("extensions.webextensions.uuids", "{\"`+auth+`\":\"`+pwmUUID+`\"}");`+"\n", 0o600)
	wr(t, dir, "storage/default/moz-extension+++"+pwmUUID+"/idb/1.sqlite", "x", 0o644)
	if got := SignInNotices(dir); len(got) != 0 {
		t.Errorf("with data: %q", got)
	}
}
