package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"foxsync/internal/state"
)

func TestChangeList(t *testing.T) {
	var names []string
	for i := range 14 {
		names = append(names, "n"+strconv.Itoa(i))
	}
	if got := ChangeList(names, 0); got != "n0, n1, n2, n3, n4, n5, n6, n7, n8, n9 and 4 more" {
		t.Fatal(got)
	}
	long := []string{strings.Repeat("a", 100), strings.Repeat("b", 100), "c"}
	if got := ChangeList(long, 200); len(got) > 200 || !strings.HasSuffix(got, " and 2 more") {
		t.Fatal(got)
	}
}

func put(t *testing.T, m state.Mapping, rel, content string) {
	t.Helper()
	p := filepath.Join(m.Path, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func layerResult(t *testing.T, res []LayerResult, layer string) LayerResult {
	t.Helper()
	i := slices.IndexFunc(res, func(r LayerResult) bool { return r.Layer == layer })
	if i < 0 {
		t.Fatalf("no result for %s: %+v", layer, res)
	}
	return res[i]
}

// What a round uploaded is named, without any value.
func TestRoundNamesWhatItUploads(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	writePrefs(t, r.ma, `"k", "secret-value"`, `"shared.pref", "1"`)
	put(t, r.ma, "chrome/userChrome.css", "/* one */")
	res, err := r.a.PushProfile(r.ctx, r.ma)
	if err != nil {
		t.Fatal(err)
	}
	if got := layerResult(t, res, "common").Changed; !slices.Equal(got, []string{"chrome/userChrome.css", "k"}) {
		t.Fatalf("named: %v", got)
	}
}
