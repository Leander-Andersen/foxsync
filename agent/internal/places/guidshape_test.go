package places

import "testing"

func shapeTree(g string) *Tree {
	return &Tree{Nodes: map[string]Node{
		"root________": {Type: TypeFolder},
		"toolbar_____": {Parent: "root________", Type: TypeFolder},
		g:              {Parent: "toolbar_____", Type: TypeBookmark, URL: "https://example.org/"},
	}}
}

func TestGuidShapeFollowsTheFamily(t *testing.T) {
	const uuid = "0bc5d13f-2cba-4d74-951f-3f233fe6c908"
	if err := shapeTree("abcdefghijkl").Validate(); err != nil {
		t.Errorf("a Places guid in a Firefox tree: %v", err)
	}
	if shapeTree(uuid).Validate() == nil {
		t.Error("a UUID must not pass in a Firefox tree (it would be written into places.sqlite)")
	}
	if err := shapeTree(uuid).ValidateChromium(); err != nil {
		t.Errorf("a UUID in a Chromium tree: %v", err)
	}
	if shapeTree("abcdefghijkl").ValidateChromium() == nil {
		t.Error("a 12-character guid must not pass in a Chromium tree")
	}
	if shapeTree(uuid[:35]+"'").ValidateChromium() == nil {
		t.Error("a quote in a guid")
	}
}
