package chromium

import (
	"encoding/json"
	"strings"
	"testing"

	"foxsync/internal/places"
)

// The shape Opera 142 writes: the user's "Other bookmarks" is custom_root.userRoot, "other" holds imported ones, and
// speed dials and the like sit beside them.
const operaBookmarks = `{"checksum":"x","roots":{
 "bookmark_bar":{"children":[],"guid":"0bc5d13f-2cba-5d74-951f-3f233fe6c908","id":"1","name":"Bookmarks bar","type":"folder"},
 "custom_root":{
  "speedDial":{"children":[{"guid":"aaaaaaaa-0000-4000-8000-000000000001","id":"11","name":"Dial","type":"url","url":"https://dial.example/","meta_info":{"k":"v"}}],"guid":"aaaaaaaa-0000-4000-8000-000000000006","id":"6","name":"Speed Dials","type":"folder"},
  "userRoot":{"children":[{"guid":"aaaaaaaa-0000-4000-8000-000000000002","id":"12","name":"Mine","type":"url","url":"https://mine.example/"}],"guid":"aaaaaaaa-0000-4000-8000-000000000005","id":"5","name":"Other bookmarks","type":"folder"}},
 "other":{"children":[{"guid":"aaaaaaaa-0000-4000-8000-000000000003","id":"13","name":"Imported","type":"url","url":"https://imported.example/"}],"guid":"82b081ec-3dd3-529c-8475-ab6c344590dd","id":"2","name":"Imported bookmarks","type":"folder"},
 "synced":{"children":[],"guid":"4cf2e351-0e85-532b-bb37-df045d8f8d0f","id":"3","name":"Mobile bookmarks","type":"folder"}},"version":1}`

func TestOperaBookmarks(t *testing.T) {
	tree, err := DecodeBookmarks([]byte(operaBookmarks))
	if err != nil {
		t.Fatal(err)
	}
	var urls []string
	for _, g := range tree.Children("unfiled_____") {
		urls = append(urls, tree.Nodes[g].URL)
	}
	if got := strings.Join(urls, " "); got != "https://mine.example/ https://imported.example/" {
		t.Fatalf("other bookmarks: %s", got)
	}
	tree.Nodes["bbbbbbbb-0000-4000-8000-000000000001"] = places.Node{Parent: "unfiled_____", Type: places.TypeBookmark, Index: 2, Title: "New", URL: "https://new.example/"}
	out, err := EncodeBookmarks(tree, []byte(operaBookmarks))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Roots struct {
			Custom map[string]bmNode `json:"custom_root"`
			Other  bmNode            `json:"other"`
		} `json:"roots"`
	}
	if err := json.Unmarshal(out, &f); err != nil {
		t.Fatal(err)
	}
	names := func(n bmNode) (s string) {
		for _, c := range n.Children {
			s += c.Name + ";"
		}
		return
	}
	if got := names(f.Roots.Custom["userRoot"]); got != "Mine;New;" {
		t.Errorf("Opera's Other bookmarks: %s", got)
	}
	if got := names(f.Roots.Other); got != "Imported;" {
		t.Errorf("imported: %s", got)
	}
	if got := f.Roots.Custom["speedDial"]; names(got) != "Dial;" || got.Children[0].MetaInfo["k"] != "v" {
		t.Errorf("speed dials were not kept: %+v", got)
	}
	// custom folders count in the checksum
	changed := strings.Replace(string(out), "https://dial.example/", "https://dial.example/x", 1)
	if Checksum(out) != StoredChecksum(out) || Checksum([]byte(changed)) == StoredChecksum(out) {
		t.Error("checksum does not cover Opera's folders")
	}
}
