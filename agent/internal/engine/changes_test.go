package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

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

// A file that is the only difference round after round waits longer each time; anything else takes it along.
func TestSelfChangingFileWaits(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	now := time.Now()
	r.a.now = func() time.Time { return now }
	n := 0
	round := func(ctx context.Context, after time.Duration) LayerResult {
		t.Helper()
		now = now.Add(after)
		n++
		put(t, r.ma, "chrome/userChrome.css", "/* "+strconv.Itoa(n)+" */")
		res, err := r.a.PushProfile(ctx, r.ma)
		if err != nil {
			t.Fatal(err)
		}
		return layerResult(t, res, "common")
	}
	bg := Background(r.ctx)
	want := func(x LayerResult, status string) {
		t.Helper()
		if x.Status != status {
			t.Fatalf("round %d: %s, want %s (%+v)", n, x.Status, status, r.a.St.SelfChanges(r.ma.Key(), "common"))
		}
	}
	for range 3 {
		want(round(bg, 10*time.Minute), StPushed)
	}
	head := r.head()
	want(round(bg, 10*time.Minute), StWaiting)
	if r.head() != head || r.a.WaitingNote(r.ma, "common") == "" {
		t.Fatal("waits, but was committed or is not said")
	}
	s, err := r.a.StatusProfile(r.ctx, r.ma, true)
	if err != nil {
		t.Fatal(err)
	}
	if l := s.Layers[0]; l.Waiting == "" || l.Changed == nil || !*l.Changed || !slices.Equal(l.Changes, []string{"chrome/userChrome.css"}) {
		t.Fatalf("status: %+v", l)
	}
	want(round(bg, 10*time.Minute), StPushed) // 20 minutes since the last upload
	want(round(bg, 30*time.Minute), StWaiting)
	want(round(bg, 10*time.Minute), StPushed) // 40
	want(round(bg, 50*time.Minute), StWaiting)
	want(round(bg, 10*time.Minute), StPushed) // 60, and no longer after that
	want(round(bg, 50*time.Minute), StWaiting)
	want(round(bg, 10*time.Minute), StPushed)

	// another file edited in between does not start the count over
	want(round(bg, time.Minute), StWaiting)
	n--
	css, _ := os.ReadFile(filepath.Join(r.ma.Path, "chrome/userChrome.css"))
	put(t, r.ma, "handlers.json", `{"a":1}`)
	put(t, r.ma, "chrome/userChrome.css", "/* "+strconv.Itoa(n-1)+" */")
	_, _ = r.a.PushProfile(r.ctx, r.ma)
	put(t, r.ma, "handlers.json", `{"a":2}`)
	res, err := r.a.PushProfile(bg, r.ma)
	if err != nil {
		t.Fatal(err)
	}
	want(layerResult(t, res, "common"), StPushed)
	put(t, r.ma, "chrome/userChrome.css", string(css))
	want(round(bg, time.Minute), StWaiting)

	// a sync by hand, and the sync when the browser closes, upload at once
	want(round(bg, time.Minute), StWaiting)
	want(round(r.ctx, time.Minute), StPushed)
	if r.a.WaitingNote(r.ma, "common") != "" {
		t.Fatal("still said to wait")
	}

	// a change of the user goes at the normal time and takes the waiting file along
	want(round(bg, time.Minute), StWaiting)
	writePrefs(t, r.ma, `"k", "mine"`, `"shared.pref", "1"`)
	x := round(bg, time.Minute)
	want(x, StPushed)
	if !slices.Equal(x.Changed, []string{"chrome/userChrome.css", "k"}) {
		t.Fatalf("named: %v", x.Changed)
	}
	// and the count of the file alone is not reset
	want(round(bg, 10*time.Minute), StWaiting)

	// the browser closes: everything reaches the other computer
	if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
		t.Fatal(out.Err)
	}
	if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
		t.Fatal(out.Err)
	}
	b, err := os.ReadFile(filepath.Join(r.mb.Path, "chrome/userChrome.css"))
	if err != nil || string(b) != "/* "+strconv.Itoa(n)+" */" || !strings.Contains(prefsText(t, r.mb), "mine") {
		t.Fatalf("the other computer: %q %v", b, err)
	}
}

// A change of another kind in the browser's own layer takes what waits in the common layer along.
func TestOtherLayersChangeTakesWaitingAlong(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	push := func(css string) []LayerResult {
		t.Helper()
		put(t, r.ma, "chrome/userChrome.css", css)
		res, err := r.a.PushProfile(Background(r.ctx), r.ma)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for _, c := range []string{"1", "2", "3"} {
		push(c)
	}
	if got := layerResult(t, push("4"), "common"); got.Status != StWaiting {
		t.Fatal(got.Status)
	}
	put(t, r.ma, "xulstore.json", `{"a":1}`)
	res := push("5")
	if got := layerResult(t, res, r.ma.Family); got.Status != StPushed {
		t.Fatalf("own layer: %+v", got)
	}
	if got := layerResult(t, res, "common"); got.Status != StWaiting {
		t.Fatalf("a file alone does not take it along: %+v", got)
	}
	put(t, r.ma, "permissions.sqlite", "not a database, any bytes")
	res = push("6")
	if got := layerResult(t, res, "common"); got.Status != StPushed {
		t.Fatalf("common: %+v / %+v", got, res)
	}
}
